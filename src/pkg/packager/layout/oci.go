// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package layout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/internal/checksum"
	"github.com/zarf-dev/zarf/src/internal/pkgcfg"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/errdef"
)

const (
	// ZarfLayerMediaTypeBlob is the media type for all Zarf package layer blobs.
	ZarfLayerMediaTypeBlob = "application/vnd.zarf.layer.v1.blob"
	// AttachmentLayerMediaTypeBlob is the media type for a granular attachment resource layer.
	AttachmentLayerMediaTypeBlob = "application/vnd.zarf.attachment.layer.v1.blob"
	// ZarfConfigMediaType is the media type for the Zarf package manifest config.
	ZarfConfigMediaType = "application/vnd.zarf.config.v1+json"
	// ZarfComponentConfigMediaType is the media type for a v1beta1 Zarf component config OCI artifact.
	ZarfComponentConfigMediaType = "application/vnd.zarf.component.config.v1+json"
	// ComponentResourceMountPathAnnotation identifies where a component resource is mounted in its OCI artifact.
	ComponentResourceMountPathAnnotation = "dev.zarf.mountPath"
	// ResourceKindAnnotation identifies the kind of a granular package resource.
	ResourceKindAnnotation = "dev.zarf.resource.kind"
	// ResourceKindAttachment identifies an attachment resource.
	ResourceKindAttachment = "attachment"
	// ResourceKindSBOM identifies an SBOM resource.
	ResourceKindSBOM = "sbom"
	// OCITimestampFormat is the format used for the OCI timestamp annotation
	OCITimestampFormat = time.RFC3339
)

type fileSection struct {
	path   string
	offset int64
	size   int64
}

// manifestCache holds the computed OCI manifest for the package layout.
// Populated by computeManifest; nil until then.
type manifestCache struct {
	desc         ocispec.Descriptor
	manifestJSON []byte
	configBytes  []byte
	configDigest godigest.Digest
	blobs        map[godigest.Digest]fileSection // layer digest → source file section
	totalSize    int64                           // layers + config + manifest
}

// AnnotationsFromMetadata extracts OCI manifest annotations from a package definition.
func AnnotationsFromMetadata(pkg api.Package) map[string]string {
	metadata := pkg.Metadata
	annotations := map[string]string{
		ocispec.AnnotationTitle:       metadata.Name,
		ocispec.AnnotationDescription: metadata.Description,
	}
	if url := metadata.URL; url != "" {
		annotations[ocispec.AnnotationURL] = url
	}
	if authors := metadata.Authors; authors != "" {
		annotations[ocispec.AnnotationAuthors] = authors
	}
	if documentation := metadata.Documentation; documentation != "" {
		annotations[ocispec.AnnotationDocumentation] = documentation
	}
	if source := metadata.Source; source != "" {
		annotations[ocispec.AnnotationSource] = source
	}
	if vendor := metadata.Vendor; vendor != "" {
		annotations[ocispec.AnnotationVendor] = vendor
	}
	// Explicit annotations take precedence over generated OCI annotations.
	maps.Copy(annotations, metadata.Annotations)
	return annotations
}

func resourceAnnotations(resourcePath string, pkg api.Package) map[string]string {
	annotations := map[string]string{
		ocispec.AnnotationTitle: resourcePath,
	}
	if !UsesGranularResourceLayout(pkg) {
		return annotations
	}

	switch {
	case strings.HasPrefix(resourcePath, AttachmentsDir+"/"):
		annotations[ResourceKindAnnotation] = ResourceKindAttachment
	case strings.HasPrefix(resourcePath, SBOMResourcesDir+"/"):
		annotations[ResourceKindAnnotation] = ResourceKindSBOM
	}
	return annotations
}

func resourceMediaType(resourcePath string, pkg api.Package) string {
	if UsesGranularResourceLayout(pkg) {
		switch {
		case strings.HasPrefix(resourcePath, AttachmentsDir+"/"):
			return AttachmentLayerMediaTypeBlob
		case strings.HasPrefix(resourcePath, SBOMResourcesDir+"/"):
			return SBOMMediaTypeSyftJSON
		}
	}
	return ZarfLayerMediaTypeBlob
}

// computeManifest builds the OCI manifest for this layout, caches the result,
// and sets p.digest.
//
// SHA256s for most files are read from checksums.txt (already computed at build
// time), so only the small files excluded from that list (zarf.yaml, checksums.txt
// itself, and post-signing provenance files) are read from disk.
func (p *PackageLayout) computeManifest(ctx context.Context) error {
	return p.computeManifestWithMaxLayerSize(ctx, 0)
}

// OCIPublishSource is a read-only OCI graph and its root descriptor for publishing.
type OCIPublishSource struct {
	oras.ReadOnlyTarget
	Root      ocispec.Descriptor
	TotalSize int64
}

// OCIContentForPublish prepares an OCI source without changing the layout's
// manifest. The source shares the original files and must not outlive the layout.
// A zero maxLayerSizeMB uses the layout's existing unchunked manifest.
func (p *PackageLayout) OCIContentForPublish(ctx context.Context, maxLayerSizeMB int) (OCIPublishSource, error) {
	if !p.IsPushable() {
		return OCIPublishSource{}, fmt.Errorf("package layout is not pushable; manifest cache must be computed before publishing")
	}
	if maxLayerSizeMB < 0 {
		return OCIPublishSource{}, fmt.Errorf("max layer size cannot be negative")
	}
	const bytesPerMiB = int64(1024 * 1024)
	maxLayerSize := int64(maxLayerSizeMB) * bytesPerMiB
	if maxLayerSize/bytesPerMiB != int64(maxLayerSizeMB) {
		return OCIPublishSource{}, fmt.Errorf("max layer size is too large")
	}
	view := *p
	if maxLayerSize != 0 {
		if err := view.computeManifestWithMaxLayerSize(ctx, maxLayerSize); err != nil {
			return OCIPublishSource{}, err
		}
	}
	return OCIPublishSource{ReadOnlyTarget: &view, Root: view.cache.desc, TotalSize: view.cache.totalSize}, nil
}

func (p *PackageLayout) computeManifestWithMaxLayerSize(ctx context.Context, maxLayerSize int64) error {
	// Parse checksums.txt into relpath → sha256hex.
	checksumsPath := filepath.Join(p.dirPath, Checksums)
	checksumsBytes, err := os.ReadFile(checksumsPath)
	if err != nil {
		return fmt.Errorf("reading checksums file: %w", err)
	}
	checksumMap := map[string]string{}
	for _, line := range strings.Split(string(checksumsBytes), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			return fmt.Errorf("invalid checksum line: %q", line)
		}
		checksumMap[parts[1]] = parts[0] // relpath → sha256hex
	}

	// Read the zarf.yaml from disk rather than using the in-memory package
	// definition, which may have been component-filtered or otherwise mutated
	// after load.
	zarfYAMLBytes, err := os.ReadFile(filepath.Join(p.dirPath, ZarfYAML))
	if err != nil {
		return fmt.Errorf("reading %s for manifest: %w", ZarfYAML, err)
	}
	configDefinition, configPackage, err := pkgcfg.ParseMultiDocNative(ctx, zarfYAMLBytes)
	if err != nil {
		return fmt.Errorf("parsing %s for manifest: %w", ZarfYAML, err)
	}

	files, err := p.Files()
	if err != nil {
		return err
	}

	var (
		descs          []ocispec.Descriptor
		totalLayerSize int64
		blobs          = map[godigest.Digest]fileSection{}
		chunked        bool
	)
	for filePath := range files {
		rel, err := filepath.Rel(p.dirPath, filePath)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		var fileDigest godigest.Digest
		var fileSize int64

		switch {
		case checksumMap[rel] != "":
			// Pre-computed hash; only stat for size (no file read).
			fileDigest, err = godigest.Parse("sha256:" + checksumMap[rel])
			if err != nil {
				return fmt.Errorf("invalid checksum for %q: %w", rel, err)
			}
			info, err := os.Stat(filePath)
			if err != nil {
				return err
			}
			fileSize = info.Size()
		case rel == Checksums:
			// checksums.txt is excluded from its own content but is a layer; we
			// already have its bytes from the read above.
			fileDigest = godigest.FromBytes(checksumsBytes)
			fileSize = int64(len(checksumsBytes))
		default:
			// zarf.yaml and post-signing provenance files (signature, bundle) are
			// small — read from disk.
			hex, err := checksum.GetSHA256OfFile(filePath)
			if err != nil {
				return err
			}
			fileDigest, err = godigest.Parse("sha256:" + hex)
			if err != nil {
				return fmt.Errorf("computing sha256 for %q: %w", rel, err)
			}
			info, err := os.Stat(filePath)
			if err != nil {
				return err
			}
			fileSize = info.Size()
		}

		if maxLayerSize > 0 && isChunkableComponentArchive(rel) && fileSize > maxLayerSize {
			file, err := os.Open(filePath)
			if err != nil {
				return fmt.Errorf("opening %q for chunking: %w", rel, err)
			}
			fullDigester := godigest.SHA256.Digester()
			for offset := int64(0); offset < fileSize; offset += maxLayerSize {
				chunkSize := min(maxLayerSize, fileSize-offset)
				digester := godigest.SHA256.Digester()
				if _, copyErr := io.Copy(io.MultiWriter(digester.Hash(), fullDigester.Hash()), io.NewSectionReader(file, offset, chunkSize)); copyErr != nil {
					return fmt.Errorf("hashing chunk for %q at offset %d: %w", rel, offset, errors.Join(copyErr, file.Close()))
				}
				chunkDigest := digester.Digest()
				annotations := resourceAnnotations(rel, configPackage)
				annotations[ocispec.AnnotationTitle] = chunkTitle(rel, offset)
				annotations[oci.ZarfChunkPathAnnotation] = rel
				annotations[oci.ZarfChunkOffsetAnnotation] = strconv.FormatInt(offset, 10)
				annotations[oci.ZarfChunkTotalSizeAnnotation] = strconv.FormatInt(fileSize, 10)
				descs = append(descs, ocispec.Descriptor{
					MediaType:   oci.ZarfChunkLayerMediaType,
					Digest:      chunkDigest,
					Size:        chunkSize,
					Annotations: annotations,
				})
				blobs[chunkDigest] = fileSection{path: filePath, offset: offset, size: chunkSize}
				totalLayerSize += chunkSize
			}
			if err := file.Close(); err != nil {
				return fmt.Errorf("closing %q after chunking: %w", rel, err)
			}
			if actualDigest := fullDigester.Digest(); actualDigest != fileDigest {
				return fmt.Errorf("component archive %q digest changed after package validation: expected %s, found %s", rel, fileDigest, actualDigest)
			}
			chunked = true
			continue
		}

		descs = append(descs, ocispec.Descriptor{
			MediaType:   resourceMediaType(rel, configPackage),
			Digest:      fileDigest,
			Size:        fileSize,
			Annotations: resourceAnnotations(rel, configPackage),
		})
		blobs[fileDigest] = fileSection{path: filePath, size: fileSize}
		totalLayerSize += fileSize
	}

	// Sort by digest and title for deterministic ordering.
	sort.Slice(descs, func(i, j int) bool {
		if descs[i].Digest != descs[j].Digest {
			return descs[i].Digest < descs[j].Digest
		}
		return descs[i].Annotations[ocispec.AnnotationTitle] < descs[j].Annotations[ocispec.AnnotationTitle]
	})

	configBytes, err := json.Marshal(configDefinition)
	if err != nil {
		return err
	}
	configDesc := content.NewDescriptorFromBytes(ZarfConfigMediaType, configBytes)

	annotations := AnnotationsFromMetadata(configPackage)

	// Back-compatible timestamp parsing → OCI format. Fall back to zero time (epoch) if the timestamp is absent.
	t, parseErr := time.Parse(api.BuildTimestampFormat, configPackage.Build.Timestamp)
	if parseErr != nil {
		t = time.Time{}
	}
	annotations[ocispec.AnnotationCreated] = t.UTC().Format(OCITimestampFormat)
	if chunked {
		annotations[oci.ZarfChunkedManifestAnnotation] = oci.ZarfChunkedManifestVersion
	}

	memStore := memory.New()
	root, err := oras.PackManifest(ctx, memStore, oras.PackManifestVersion1_1, "", oras.PackManifestOptions{
		Layers:              descs,
		ConfigDescriptor:    &configDesc,
		ManifestAnnotations: annotations,
	})
	if err != nil {
		return fmt.Errorf("unable to pack manifest: %w", err)
	}

	manifestReader, err := memStore.Fetch(ctx, root)
	if err != nil {
		return fmt.Errorf("fetching packed manifest: %w", err)
	}
	manifestJSON, readErr := io.ReadAll(manifestReader)
	if err := errors.Join(readErr, manifestReader.Close()); err != nil {
		return fmt.Errorf("reading packed manifest: %w", err)
	}

	p.cache = &manifestCache{
		desc:         root,
		manifestJSON: manifestJSON,
		configBytes:  configBytes,
		configDigest: configDesc.Digest,
		blobs:        blobs,
		totalSize:    totalLayerSize + int64(len(configBytes)) + root.Size,
	}
	p.digest = root.Digest.String()
	return nil
}

// SetRegistryDigest records the manifest digest as resolved from a registry.
// It replaces the locally-computed digest and clears the manifest cache, since
// the registry manifest may differ (e.g. partial OCI pulls). After this call
// the layout is no longer usable as an oras.ReadOnlyTarget for pushing.
func (p *PackageLayout) SetRegistryDigest(digest string) {
	p.digest = digest
	p.cache = nil
}

// IsPushable reports whether this layout has a computed manifest cache and can
// be used as a push source. A layout with only a registry digest (e.g. from a
// partial OCI pull via SetRegistryDigest) returns false because the cache is nil.
func (p *PackageLayout) IsPushable() bool {
	return p.cache != nil
}

// TotalSize returns the total bytes that would be pushed for this package (all
// layers + config + manifest). Returns 0 if the manifest has not been computed.
func (p *PackageLayout) TotalSize() int64 {
	if p.cache == nil {
		return 0
	}
	return p.cache.totalSize
}

// Fetch implements oras.ReadOnlyTarget. It serves the manifest, config, or a
// layer blob identified by the descriptor's digest.
func (p *PackageLayout) Fetch(_ context.Context, target ocispec.Descriptor) (io.ReadCloser, error) {
	if p.cache == nil {
		return nil, errdef.ErrNotFound
	}
	switch target.Digest {
	case p.cache.desc.Digest:
		return io.NopCloser(bytes.NewReader(p.cache.manifestJSON)), nil
	case p.cache.configDigest:
		return io.NopCloser(bytes.NewReader(p.cache.configBytes)), nil
	}
	if section, ok := p.cache.blobs[target.Digest]; ok {
		file, err := os.Open(section.path)
		if err != nil {
			return nil, err
		}
		return &sectionReadCloser{Reader: io.NewSectionReader(file, section.offset, section.size), Closer: file}, nil
	}
	return nil, errdef.ErrNotFound
}

type sectionReadCloser struct {
	io.Reader
	io.Closer
}

func isChunkableComponentArchive(rel string) bool {
	if !strings.HasPrefix(rel, ComponentsDir+"/") || !strings.HasSuffix(rel, ".tar") {
		return false
	}
	return !strings.Contains(strings.TrimPrefix(rel, ComponentsDir+"/"), "/")
}

func chunkTitle(rel string, offset int64) string {
	return rel + ".chunk-" + strconv.FormatInt(offset, 10)
}

// Manifest returns the package's computed OCI manifest for use in zoci functions
func (p *PackageLayout) Manifest() (*oci.Manifest, error) {
	if p.cache == nil {
		return nil, errors.New("package OCI manifest has not been computed")
	}
	var m oci.Manifest
	if err := json.Unmarshal(p.cache.manifestJSON, &m); err != nil {
		return nil, fmt.Errorf("parsing computed manifest: %w", err)
	}
	return &m, nil
}

// Exists implements oras.ReadOnlyTarget.
func (p *PackageLayout) Exists(_ context.Context, target ocispec.Descriptor) (bool, error) {
	if p.cache == nil {
		return false, nil
	}
	if target.Digest == p.cache.desc.Digest || target.Digest == p.cache.configDigest {
		return true, nil
	}
	_, ok := p.cache.blobs[target.Digest]
	return ok, nil
}

// Resolve implements oras.ReadOnlyTarget. It accepts the manifest digest or the
// package name as a reference.
func (p *PackageLayout) Resolve(_ context.Context, reference string) (ocispec.Descriptor, error) {
	if p.cache == nil {
		return ocispec.Descriptor{}, errdef.ErrNotFound
	}
	if reference == p.digest || reference == p.Definition().Metadata.Name {
		return p.cache.desc, nil
	}
	return ocispec.Descriptor{}, errdef.ErrNotFound
}

// HasImageIndex reports whether the package layout has a multi-platform image.
// It takes a directory rather than a PackageLayout so callers assembling a
// package layout may use it as well.
func HasImageIndex(imageDir string) (bool, error) {
	idxPath := filepath.Join(imageDir, IndexJSON)
	b, err := os.ReadFile(idxPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("failed to read %s: %w", idxPath, err)
	}
	var idx ocispec.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return false, fmt.Errorf("failed to parse %s: %w", idxPath, err)
	}
	for _, m := range idx.Manifests {
		if images.IsIndex(m.MediaType) {
			return true, nil
		}
	}
	return false, nil
}
