// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/content/file"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/internal/checksum"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/pkg/utils"
)

var (
	// PackageAlwaysPull is a list of paths that will always be pulled from the remote repository.
	PackageAlwaysPull = []string{layout.ZarfYAML, layout.Checksums, layout.Signature, layout.Bundle, layout.ValuesYAML, layout.ValuesSchema} //nolint:staticcheck // layout.Signature intentionally included for backward-compat with pre-v0.72.0 packages
)

// PullPackage saves the selected package layers from the specified manifest
// revision into destinationDir.
func (r *Remote) PullPackage(ctx context.Context, root ocispec.Descriptor, destinationDir string, concurrency int, layersToPull ...ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	ref := r.Reference().String()
	l := logger.From(ctx)
	return pullPackage(ctx, l, ref, destinationDir, layersToPull, func(dst *file.Store, dir *os.Root) ([]ocispec.Descriptor, error) {
		copyOpts := r.GetDefaultCopyOpts()
		copyOpts.Concurrency = concurrency
		progress := oci.DefaultReport(l, "package pull in progress", ref)
		return r.CopyLayers(ctx, root, layersToPull, packageFileStore{Store: dst, dir: dir}, copyOpts.CopyGraphOptions, progress)
	})
}

type packageFileStore struct {
	*file.Store
	dir *os.Root
}

func (s packageFileStore) Push(ctx context.Context, layer ocispec.Descriptor, reader io.Reader) error {
	// Detach files from earlier pulls before the store opens them for writing.
	if title := layer.Annotations[ocispec.AnnotationTitle]; title != "" {
		if err := removeLayerFile(s.dir, filepath.Clean(filepath.FromSlash(title))); err != nil {
			return err
		}
	}
	return s.Store.Push(ctx, layer, reader)
}

func pullPackage(ctx context.Context, completionLogger *slog.Logger, ref, destinationDir string, layersToPull []ocispec.Descriptor, copyLayers func(*file.Store, *os.Root) ([]ocispec.Descriptor, error)) (_ []ocispec.Descriptor, err error) {
	start := time.Now()
	if len(layersToPull) == 0 {
		return nil, fmt.Errorf("no layers to pull")
	}
	pathsByDigest, err := packageLayerPaths(layersToPull)
	if err != nil {
		return nil, err
	}
	chunkedFiles, err := layout.ChunkedFiles(layersToPull)
	if err != nil {
		return nil, err
	}

	layerSize := spec.SumDescsSize(layersToPull)
	logger.From(ctx).Info("pulling package", "name", ref, "size", utils.ByteFormat(float64(layerSize), 2))

	dst, err := file.New(destinationDir)
	if err != nil {
		return nil, err
	}
	// Zarf lays out package layers itself and never relies on oras-go's annotation-driven auto-unpack
	dst.SkipUnpack = true
	defer func(dst *file.Store) {
		err2 := dst.Close()
		err = errors.Join(err, err2)
	}(dst)

	destinationDir = filepath.Clean(destinationDir)
	if err := os.MkdirAll(destinationDir, 0o777); err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(destinationDir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	defer func() { err = errors.Join(err, removeChunkLayers(dir, chunkedFiles)) }()

	copied, err := copyLayers(dst, dir)
	if err != nil {
		return nil, err
	}
	if err := restoreDuplicateLayers(dir, pathsByDigest, copied); err != nil {
		return nil, err
	}
	for _, file := range chunkedFiles {
		if err := assembleChunkedFile(dir, file); err != nil {
			return nil, err
		}
	}

	completionLogger.Info("finished pulling package layers", "duration", time.Since(start).Round(time.Millisecond*100))
	return layersToPull, nil
}

// assembleChunkedFile writes a package file from its pulled chunk layers.
func assembleChunkedFile(dir *os.Root, file layout.PackageFile) (err error) {
	name := filepath.FromSlash(file.Path)
	partial := name + ".partial"
	if err := dir.MkdirAll(filepath.Dir(name), helpers.ReadWriteExecuteUser); err != nil {
		return err
	}
	if err := removeLayerFile(dir, partial); err != nil {
		return err
	}
	output, err := dir.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, helpers.ReadWriteUser)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeLayerFile(dir, partial))
		}
	}()
	err = layout.AssembleChunks(output, file, func(chunk ocispec.Descriptor) (io.ReadCloser, error) {
		return dir.Open(filepath.FromSlash(chunk.Annotations[ocispec.AnnotationTitle]))
	})
	if err = errors.Join(err, output.Close()); err != nil {
		return err
	}
	if err := removeLayerFile(dir, name); err != nil {
		return err
	}
	return dir.Rename(partial, name)
}

// removeChunkLayers removes the pulled chunk layers of files.
func removeChunkLayers(dir *os.Root, files []layout.PackageFile) error {
	var errs []error
	for _, file := range files {
		for _, chunk := range file.Layers {
			errs = append(errs, removeLayerFile(dir, filepath.FromSlash(chunk.Annotations[ocispec.AnnotationTitle])))
		}
	}
	return errors.Join(errs...)
}

func packageLayerPaths(layers []ocispec.Descriptor) (map[digest.Digest][]string, error) {
	pathsByDigest := make(map[digest.Digest][]string, len(layers))
	digestsByPath := make(map[string]digest.Digest, len(layers))
	for _, layer := range layers {
		title := layer.Annotations[ocispec.AnnotationTitle]
		if title == "" {
			continue
		}
		name := filepath.Clean(filepath.FromSlash(title))
		if name == "." || !filepath.IsLocal(name) {
			return nil, fmt.Errorf("invalid package layer title %q", title)
		}
		if previous, exists := digestsByPath[name]; exists {
			if previous != layer.Digest {
				return nil, fmt.Errorf("package layer path %q has different digests: %s and %s", name, previous, layer.Digest)
			}
			continue
		}
		digestsByPath[name] = layer.Digest
		pathsByDigest[layer.Digest] = append(pathsByDigest[layer.Digest], name)
	}
	return pathsByDigest, nil
}

// restoreDuplicateLayers restores selected paths from the file transferred for
// each digest. The legacy graph copy leaves the choice of source file to ORAS.
func restoreDuplicateLayers(dir *os.Root, pathsByDigest map[digest.Digest][]string, copied []ocispec.Descriptor) error {
	sources := make(map[digest.Digest]string, len(copied))
	for _, layer := range copied {
		if title := layer.Annotations[ocispec.AnnotationTitle]; title != "" {
			sources[layer.Digest] = filepath.Clean(filepath.FromSlash(title))
		}
	}

	for digest, paths := range pathsByDigest {
		candidates := paths
		if copied != nil {
			candidates = nil
			if source, ok := sources[digest]; ok {
				candidates = []string{source}
			}
		}
		sourcePath, err := findLayerFile(dir, candidates)
		if err != nil {
			return fmt.Errorf("checking pulled layer %s: %w", digest, err)
		}
		if sourcePath == "" {
			return fmt.Errorf("pulled layer %s was not materialized", digest)
		}
		for _, destinationPath := range paths {
			if destinationPath == sourcePath {
				continue
			}
			if copied == nil {
				if _, err := dir.Lstat(destinationPath); err == nil {
					continue
				} else if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("checking duplicate layer destination %q: %w", destinationPath, err)
				}
			} else if err := removeLayerFile(dir, destinationPath); err != nil {
				return err
			}
			if err := linkLayerFile(dir, sourcePath, destinationPath); err != nil {
				return fmt.Errorf("restoring duplicate layer %s at %q: %w", digest, destinationPath, err)
			}
		}
	}
	return nil
}

func findLayerFile(dir *os.Root, paths []string) (string, error) {
	for _, name := range paths {
		info, err := dir.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%q is not a regular file", name)
		}
		return name, nil
	}
	return "", nil
}

func removeLayerFile(dir *os.Root, name string) error {
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("package layer path %q is not a regular file or symlink", name)
	}
	return dir.Remove(name)
}

func linkLayerFile(dir *os.Root, source, destination string) (err error) {
	if err := dir.MkdirAll(filepath.Dir(destination), helpers.ReadWriteExecuteUser); err != nil {
		return err
	}
	if err := dir.Link(source, destination); err == nil {
		return nil
	}
	input, err := dir.Open(source)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, input.Close()) }()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	output, err := dir.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	if err = errors.Join(err, output.Close()); err != nil {
		return errors.Join(err, dir.Remove(destination))
	}
	return nil
}

// AssembleLayers returns the OCI layer descriptors for the requested package resources.
// Metadata layers are always included.
func AssembleLayers(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, selection LayerSelection) ([]ocispec.Descriptor, error) {
	layers := make([]ocispec.Descriptor, 0)
	for _, path := range PackageAlwaysPull {
		desc := spec.LocateLayer(root, path)
		if !spec.IsEmptyDescriptor(desc) {
			layers = append(layers, desc)
		}
	}

	pkg, err := FetchPackageDefinition(ctx, root, fetcher)
	if err != nil {
		return nil, err
	}

	if selection.IncludeComponents || selection.IncludeImages {
		requestedComponents := selection.RequestedComponents
		if requestedComponents == nil {
			requestedComponents = pkg.Components
		}
		componentLayers, images, err := LayersFromComponents(root, pkg, requestedComponents)
		if err != nil {
			return nil, err
		}
		if selection.IncludeComponents {
			layers = append(layers, componentLayers...)
		}
		if selection.IncludeImages && len(images) > 0 {
			imageLayers, err := LayersFromImages(ctx, root, fetcher, images)
			if err != nil {
				return nil, err
			}
			layers = append(layers, imageLayers...)
		}
	}

	if selection.SBOMs != nil {
		if len(selection.SBOMs.Keys) > 0 && !layout.UsesGranularResourceLayout(pkg) {
			return nil, fmt.Errorf("SBOM selection by key requires package API version v1beta1+")
		}
		if layout.UsesGranularResourceLayout(pkg) {
			sbomLayers, err := checksumVerifiedSBOMLayers(ctx, root, fetcher, pkg, selection.SBOMs.Keys)
			if err != nil {
				return nil, err
			}
			layers = append(layers, sbomLayers...)
		} else if desc := spec.LocateLayer(root, layout.SBOMTar); !spec.IsEmptyDescriptor(desc) {
			layers = append(layers, desc)
		}
	}

	if selection.Attachments != nil {
		if layout.UsesGranularResourceLayout(pkg) {
			attachmentLayers, err := attachmentResourceLayers(root, pkg.Attachments, selection.Attachments.Keys)
			if err != nil {
				return nil, err
			}
			layers = append(layers, attachmentLayers...)
		} else if len(pkg.Attachments) > 0 {
			if desc := spec.LocateLayer(root, layout.DocumentationTar); !spec.IsEmptyDescriptor(desc) {
				layers = append(layers, desc)
			}
		}
	}
	return layers, nil
}

// attachmentResourceLayers validates every declared attachment resource before selecting the requested descriptors.
func attachmentResourceLayers(root *ocispec.Manifest, attachments map[string]string, keys []string) ([]ocispec.Descriptor, error) {
	allFileNames, err := layout.GetAttachmentFileNames(attachments, nil)
	if err != nil {
		return nil, err
	}
	selectedFileNames, err := layout.GetAttachmentFileNames(attachments, keys)
	if err != nil {
		return nil, err
	}

	declaredTitles := make(map[string]struct{}, len(allFileNames))
	for _, fileName := range allFileNames {
		declaredTitles[path.Join(layout.AttachmentsDir, fileName)] = struct{}{}
	}
	selectedTitles := make(map[string]struct{}, len(selectedFileNames))
	for _, fileName := range selectedFileNames {
		selectedTitles[path.Join(layout.AttachmentsDir, fileName)] = struct{}{}
	}

	descriptorsByTitle := make(map[string]ocispec.Descriptor, len(declaredTitles))
	for _, descriptor := range root.Layers {
		title := descriptor.Annotations[ocispec.AnnotationTitle]
		if _, declared := declaredTitles[title]; declared {
			if _, found := descriptorsByTitle[title]; found {
				return nil, fmt.Errorf("multiple OCI descriptors represent attachment resource %q", title)
			}
			descriptorsByTitle[title] = descriptor
			if descriptor.Annotations[layout.ResourceKindAnnotation] != layout.ResourceKindAttachment {
				return nil, fmt.Errorf("attachment resource %q has an invalid OCI kind", title)
			}
			if descriptor.MediaType != layout.AttachmentLayerMediaTypeBlob {
				return nil, fmt.Errorf("attachment resource %q has an invalid OCI media type %q", title, descriptor.MediaType)
			}
		} else if descriptor.Annotations[layout.ResourceKindAnnotation] == layout.ResourceKindAttachment {
			return nil, fmt.Errorf("attachment resource %q is not declared by the package", title)
		}
	}
	for title := range declaredTitles {
		if _, found := descriptorsByTitle[title]; !found {
			return nil, fmt.Errorf("attachment resource %q is missing from OCI manifest", title)
		}
	}

	layers := make([]ocispec.Descriptor, 0, len(selectedTitles))
	for _, descriptor := range root.Layers {
		if _, selected := selectedTitles[descriptor.Annotations[ocispec.AnnotationTitle]]; selected {
			layers = append(layers, descriptor)
		}
	}
	return layers, nil
}

// checksumVerifiedSBOMLayers validates every checksum-listed SBOM resource before selecting requested resources.
func checksumVerifiedSBOMLayers(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, pkg api.Package, keys []string) ([]ocispec.Descriptor, error) {
	checksumDesc := spec.LocateLayer(root, layout.Checksums)
	if spec.IsEmptyDescriptor(checksumDesc) {
		return nil, fmt.Errorf("checksums descriptor not found in OCI manifest")
	}
	checksums, err := content.FetchAll(ctx, fetcher, checksumDesc)
	if err != nil {
		return nil, fmt.Errorf("fetching checksum inventory: %w", err)
	}
	aggregateChecksum, err := checksum.GetSHA256Hash(bytes.NewReader(checksums))
	if err != nil {
		return nil, fmt.Errorf("hashing checksum inventory: %w", err)
	}
	if aggregateChecksum != pkg.Build.AggregateChecksum {
		return nil, fmt.Errorf("checksum inventory digest mismatch: expected %s, found %s", pkg.Build.AggregateChecksum, aggregateChecksum)
	}
	entries, err := checksum.Parse(checksums)
	if err != nil {
		return nil, err
	}

	descriptorsByPath := make(map[string]ocispec.Descriptor)
	for _, descriptor := range root.Layers {
		resourcePath := descriptor.Annotations[ocispec.AnnotationTitle]
		if !strings.HasPrefix(resourcePath, layout.SBOMResourcesDir+"/") {
			continue
		}
		if _, found := descriptorsByPath[resourcePath]; found {
			return nil, fmt.Errorf("multiple OCI descriptors represent SBOM resource %q", resourcePath)
		}
		descriptorsByPath[resourcePath] = descriptor
	}

	requested := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		requested[key] = struct{}{}
	}
	var declaredImageReferences map[string]struct{}
	if len(requested) > 0 {
		declaredImageReferences = layout.SBOMImageReferenceSet(pkg)
	}
	foundRequested := make(map[string]struct{}, len(requested))
	layers := []ocispec.Descriptor{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Path, layout.SBOMResourcesDir+"/") {
			continue
		}
		descriptor, found := descriptorsByPath[entry.Path]
		if !found {
			return nil, fmt.Errorf("SBOM resource %q is missing from OCI manifest", entry.Path)
		}
		if descriptor.Annotations[ocispec.AnnotationTitle] != entry.Path {
			return nil, fmt.Errorf("SBOM resource %q has an invalid OCI title", entry.Path)
		}
		if descriptor.Annotations[layout.ResourceKindAnnotation] != layout.ResourceKindSBOM {
			return nil, fmt.Errorf("SBOM resource %q has an invalid OCI kind", entry.Path)
		}
		if descriptor.MediaType != layout.SBOMMediaTypeSyftJSON {
			return nil, fmt.Errorf("SBOM resource %q has an invalid OCI media type %q", entry.Path, descriptor.MediaType)
		}
		if descriptor.Digest.String() != string(api.ChecksumSHA256)+":"+entry.Digest {
			return nil, fmt.Errorf("SBOM resource %q has an OCI digest that does not match checksums.txt", entry.Path)
		}
		if len(requested) == 0 {
			layers = append(layers, descriptor)
			continue
		}
		kind, identifier, supported := layout.ParseSBOMResourcePath(entry.Path)
		if !supported {
			continue
		}
		selected := false
		for key := range requested {
			if !layout.SBOMKeyMatchesResource(kind, identifier, key, declaredImageReferences) {
				continue
			}
			foundRequested[key] = struct{}{}
			selected = true
		}
		if selected {
			layers = append(layers, descriptor)
		}
	}
	for _, key := range keys {
		if _, found := foundRequested[key]; !found {
			return nil, fmt.Errorf("SBOM key %q not found in package", key)
		}
	}
	return layers, nil
}

// LayersFromComponents returns the layers for the requested components and
// the set of images those components reference, selecting from root.
func LayersFromComponents(root *ocispec.Manifest, pkg api.Package, requestedComponents []api.Component) ([]ocispec.Descriptor, map[string]bool, error) {
	files, err := layout.IndexPackageFiles(root)
	if err != nil {
		return nil, nil, err
	}
	layers := make([]ocispec.Descriptor, 0)

	images := map[string]bool{}
	tarballFormat := "%s.tar"
	for _, rc := range requestedComponents {
		componentIndex := slices.IndexFunc(pkg.Components, func(component api.Component) bool {
			return component.Name == rc.Name
		})
		if componentIndex == -1 {
			return nil, nil, fmt.Errorf("component %s does not exist in this package", rc.Name)
		}
		component := pkg.Components[componentIndex]
		for _, image := range component.GetImages() {
			images[image] = true
		}
		if file, found := files.Find(path.Join(layout.ComponentsDir, fmt.Sprintf(tarballFormat, component.Name))); found {
			layers = append(layers, file.Layers...)
		}
	}
	return layers, images, nil
}

// LayersFromImages returns the image blob layers referenced by imageList, selecting
// from root. fetcher reads image manifests/indexes to walk multi-arch children.
func LayersFromImages(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, imageList map[string]bool) ([]ocispec.Descriptor, error) {
	index, err := oci.FetchJSONFile[*ocispec.Index](ctx, fetcher, root, layout.IndexPath)
	if err != nil {
		return nil, err
	}

	layers := make([]ocispec.Descriptor, 0)

	layers = append(layers, spec.LocateLayer(root, layout.IndexPath), spec.LocateLayer(root, layout.OCILayoutPath))

	for image := range imageList {
		// use docker's transform lib to parse the image ref
		// this properly mirrors the logic within create
		refInfo, err := transform.ParseImageRef(image)
		if err != nil {
			return nil, fmt.Errorf("failed to parse image ref %q: %w", image, err)
		}

		entryIndex := slices.IndexFunc(index.Manifests, func(layer ocispec.Descriptor) bool {
			return layer.Annotations[ocispec.AnnotationBaseImageName] == refInfo.Reference
		})
		if entryIndex == -1 {
			return nil, fmt.Errorf("image %q not found in package index", refInfo.Reference)
		}
		entry := index.Manifests[entryIndex]

		layers = append(layers, spec.LocateLayer(root, filepath.Join(layout.ImagesBlobsDir, entry.Digest.Encoded())))

		switch {
		case images.IsIndex(entry.MediaType):
			childLayers, err := layersFromIndexChildren(ctx, root, fetcher, entry)
			if err != nil {
				return nil, err
			}
			layers = append(layers, childLayers...)
		case images.IsManifest(entry.MediaType):
			manifestLayers, err := layersFromManifestChildren(ctx, root, fetcher, entry)
			if err != nil {
				return nil, err
			}
			layers = append(layers, manifestLayers...)
		default:
			return nil, fmt.Errorf("unexpected media type %q for image %s", entry.MediaType, entry.Digest)
		}
	}
	// Remove duplicate descriptors in case of shared base layers
	return spec.RemoveDuplicateDescriptors(layers), nil
}

func layersFromManifestChildren(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, manifestDesc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	manifest, err := oci.FetchJSONFile[*ocispec.Manifest](ctx, fetcher, root, filepath.Join(layout.ImagesBlobsDir, manifestDesc.Digest.Encoded()))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch manifest %s: %w", manifestDesc.Digest, err)
	}
	layers := make([]ocispec.Descriptor, 0, len(manifest.Layers)+1)
	if manifest.Config.Digest != "" {
		layers = append(layers, spec.LocateLayer(root, filepath.Join(layout.ImagesBlobsDir, manifest.Config.Digest.Encoded())))
	}
	for _, layer := range manifest.Layers {
		layers = append(layers, spec.LocateLayer(root, filepath.Join(layout.ImagesBlobsDir, layer.Digest.Encoded())))
	}
	return layers, nil
}

func layersFromIndexChildren(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, indexDesc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	idx, err := oci.FetchJSONFile[*ocispec.Index](ctx, fetcher, root, filepath.Join(layout.ImagesBlobsDir, indexDesc.Digest.Encoded()))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch child index %s: %w", indexDesc.Digest, err)
	}
	layers := make([]ocispec.Descriptor, 0, len(idx.Manifests))
	for _, child := range idx.Manifests {
		layers = append(layers, spec.LocateLayer(root, filepath.Join(layout.ImagesBlobsDir, child.Digest.Encoded())))
		switch {
		case images.IsIndex(child.MediaType):
			nestedLayers, err := layersFromIndexChildren(ctx, root, fetcher, child)
			if err != nil {
				return nil, err
			}
			layers = append(layers, nestedLayers...)
		case images.IsManifest(child.MediaType):
			manifestLayers, err := layersFromManifestChildren(ctx, root, fetcher, child)
			if err != nil {
				return nil, err
			}
			layers = append(layers, manifestLayers...)
		default:
			return nil, fmt.Errorf("unexpected media type %q for index child %s", child.MediaType, child.Digest)
		}
	}
	return layers, nil
}

// AssembleLayers returns the OCI layer descriptors for the requested package resources.
func (r *Remote) AssembleLayers(ctx context.Context, selection LayerSelection) ([]ocispec.Descriptor, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return AssembleLayers(ctx, root, r, selection)
}

// LayersFromComponents returns the layers for the requested components and
// the set of images those components reference, selecting from root.
func (r *Remote) LayersFromComponents(ctx context.Context, pkg api.Package, requestedComponents []api.Component) ([]ocispec.Descriptor, map[string]bool, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return []ocispec.Descriptor{}, map[string]bool{}, err
	}
	return LayersFromComponents(root, pkg, requestedComponents)
}

// LayersFromImages returns the layers for the given images to pull from OCI.
func (r *Remote) LayersFromImages(ctx context.Context, imageList map[string]bool) ([]ocispec.Descriptor, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return []ocispec.Descriptor{}, err
	}
	return LayersFromImages(ctx, root, r, imageList)
}
