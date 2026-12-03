// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package component handles publishing remote components
package component

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"time"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/feature"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/packager/load"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/pkg/zoci"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	ocistore "oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry"
)

const componentLayerMediaType = "application/vnd.zarf.component.layer.v1.blob"

// PublishOptions declares parameters for publishing a v1beta1 component config.
type PublishOptions struct {
	// CachePath stores remote component imports locally when non-empty.
	CachePath string
	// OCIConcurrency configures the number of blobs pushed in parallel.
	OCIConcurrency int
	// Retries is the number of attempts to make when publishing fails.
	Retries int
	// SignManifestOptions configures an optional signature published after the component artifact.
	// A nil value publishes without signing.
	SignManifestOptions *signing.SignManifestOptions
	types.RemoteOptions
}

// Publish validates a v1beta1 ZarfComponentConfig and publishes it as an OCI artifact.
//
// Deprecated: Use [PublishTo] with [oci.Reference].
func Publish(ctx context.Context, componentPath string, destination registry.Reference, opts PublishOptions) (registry.Reference, error) {
	tag, digest := ocitransport.SplitLegacySelector(destination.Reference)
	ref, err := PublishTo(ctx, componentPath, oci.Reference{
		Registry:   destination.Registry,
		Repository: destination.Repository,
		Tag:        tag,
		Digest:     digest,
	}, opts)
	return registry.Reference{Registry: ref.Registry, Repository: ref.Repository, Reference: ref.Selector()}, err
}

// PublishTo validates and publishes a v1beta1 ZarfComponentConfig to a registry
// or namespace. It derives the full reference from the component metadata and variant.
func PublishTo(ctx context.Context, componentPath string, destination oci.Reference, opts PublishOptions) (oci.Reference, error) {
	if !feature.IsEnabled(feature.V1Beta1) {
		return oci.Reference{}, fmt.Errorf("publishing a %s component requires the %q feature. Run again with --features=%s=true",
			v1beta1.APIVersion, feature.V1Beta1, feature.V1Beta1)
	}
	if err := destination.ValidateRegistry(); err != nil {
		return oci.Reference{}, fmt.Errorf("invalid registry: %w", err)
	}

	component, err := load.ComponentConfig(componentPath)
	if err != nil {
		return oci.Reference{}, err
	}
	if component.Metadata.Version == "" {
		return oci.Reference{}, errors.New("version is required for publishing")
	}
	resolved, err := load.ResolveComponentConfigImports(ctx, component, componentPath, opts.RemoteOptions, opts.CachePath)
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to resolve component imports: %w", err)
	}
	component = resolved.Component
	if err := load.ValidateRemoteKustomizeRestrictions(component.Component); err != nil {
		return oci.Reference{}, err
	}
	resourceSet, err := resolved.MaterializeResources(ctx, componentPath)
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to materialize imported component resources: %w", err)
	}
	defer func() {
		if err := resourceSet.Close(); err != nil {
			logger.From(ctx).Warn("unable to clean up imported component resources", "error", err)
		}
	}()

	componentRef, err := componentReference(destination, component)
	if err != nil {
		return oci.Reference{}, err
	}
	component.PublishData.ZarfVersion = config.CLIVersion
	component, resources, err := normalizeComponentResources(component, resolved.ImportedSchemas, resourceSet)
	if err != nil {
		return oci.Reference{}, err
	}
	componentJSON, err := json.Marshal(component)
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to marshal component config: %w", err)
	}

	stagingDir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to create component staging directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(stagingDir); err != nil {
			logger.From(ctx).Warn("unable to clean up component staging directory", "error", err)
		}
	}()

	store, err := ocistore.NewWithContext(ctx, stagingDir)
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to create component staging store: %w", err)
	}
	configDescriptor := content.NewDescriptorFromBytes(layout.ZarfComponentConfigMediaType, componentJSON)
	if err := store.Push(ctx, configDescriptor, bytes.NewReader(componentJSON)); err != nil {
		return oci.Reference{}, fmt.Errorf("unable to stage component config: %w", err)
	}
	layers, err := stageComponentResources(ctx, store, resources)
	if err != nil {
		return oci.Reference{}, err
	}
	manifest, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, "", oras.PackManifestOptions{
		ConfigDescriptor: &configDescriptor,
		Layers:           layers,
		ManifestAnnotations: map[string]string{
			ocispec.AnnotationTitle:       component.Metadata.Name,
			ocispec.AnnotationDescription: component.Metadata.Description,
			ocispec.AnnotationVersion:     component.Metadata.Version,
		},
	})
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to create component artifact: %w", err)
	}
	remote, err := oci.NewRemote(ctx, componentRef.Registry, componentRef.Repository, oci.RemoteOptions{
		AllowPlainHTTP:        opts.PlainHTTP,
		InsecureSkipTLSVerify: opts.InsecureSkipTLSVerify,
		UserAgent:             "zarf/" + config.CLIVersion,
	})
	if err != nil {
		return oci.Reference{}, fmt.Errorf("unable to connect to component registry: %w", err)
	}

	totalSize := configDescriptor.Size + manifest.Size
	for _, layer := range layers {
		totalSize += layer.Size
	}
	published, err := pushComponentArtifact(ctx, store, manifest, remote, componentRef, component.Variant.Architecture, totalSize, opts)
	if err != nil {
		return oci.Reference{}, err
	}
	if opts.SignManifestOptions != nil {
		immutableRef := componentRef
		immutableRef.Tag, immutableRef.Digest = "", published.Digest.String()
		if err := signing.SignManifest(ctx, immutableRef.String(), *opts.SignManifestOptions, opts.RemoteOptions); err != nil {
			return oci.Reference{}, fmt.Errorf("failed to sign published component: %w", err)
		}
	}
	if err := remote.Tag(ctx, published, componentRef.Tag); err != nil {
		return oci.Reference{}, fmt.Errorf("tag published component: %w", err)
	}
	logger.From(ctx).Info("published component", "destination", helpers.OCIURLPrefix+componentRef.String())
	return componentRef, nil
}

func pushComponentArtifact(ctx context.Context, store oci.ContentSource, manifest ocispec.Descriptor, remote *oci.Remote, componentRef oci.Reference, architecture string, totalSize int64, opts PublishOptions) (ocispec.Descriptor, error) {
	l := logger.From(ctx)
	start := time.Now()

	if opts.OCIConcurrency == 0 {
		opts.OCIConcurrency = zoci.DefaultConcurrency
	}
	destination := componentRef.String()
	uploadOptions := oci.PushGraphOptions{
		Concurrency: opts.OCIConcurrency,
		TotalBytes:  totalSize,
		OnProgress:  ocitransport.DefaultReport(l, "component publish in progress", destination),
	}
	published := manifest
	err := zoci.Retry(ctx, opts.Retries,
		func() error {
			existing, err := remote.Resolve(ctx, componentRef.Tag)
			if err != nil && !errors.Is(err, oci.ErrNotFound) {
				return err
			}
			if architecture == "" && err == nil && existing.MediaType == ocispec.MediaTypeImageIndex {
				return fmt.Errorf("cannot publish architecture-generic component: %s already contains architecture-specific variants", destination)
			}
			if architecture != "" && err == nil && existing.MediaType != ocispec.MediaTypeImageIndex {
				return fmt.Errorf("cannot publish architecture-specific component: %s already contains an architecture-generic artifact", destination)
			}
			l.Info("pushing component to registry", "destination", destination, "size", utils.ByteFormat(float64(totalSize), 2))
			if err := remote.PushGraph(ctx, store, manifest, uploadOptions); err != nil {
				return err
			}
			if architecture != "" {
				indexedManifest := manifest
				indexedManifest.Platform = &ocispec.Platform{Architecture: architecture}
				published, err = pushComponentIndex(ctx, remote, existing, indexedManifest)
				return err
			}
			return nil
		},
	)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("component publish failed: %w", err)
	}

	l.Info("completed component publish", "destination", destination, "duration", time.Since(start).Round(100*time.Millisecond))
	return published, nil
}

func pushComponentIndex(ctx context.Context, remote *oci.Remote, previous, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	index := ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
	}
	if previous.Digest != "" {
		var err error
		index, err = ocitransport.FetchJSON[ocispec.Index](ctx, remote, previous)
		if err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("reading existing component index: %w", err)
		}
	}
	for i, entry := range index.Manifests {
		if entry.Platform != nil && entry.Platform.Architecture == manifest.Platform.Architecture {
			index.Manifests[i] = manifest
			return remote.PushIndex(ctx, index)
		}
	}
	index.Manifests = append(index.Manifests, manifest)
	return remote.PushIndex(ctx, index)
}

// stageComponentResources includes local component resources while leaving remote resources to
// be fetched when the component is imported during package creation.
func stageComponentResources(ctx context.Context, store content.Storage, resources normalizedComponentResources) ([]ocispec.Descriptor, error) {
	cleanupImageLayout, err := addComponentImageLayout(ctx, resources.imageArchives, resources.architecture, resources.resources)
	if err != nil {
		return nil, err
	}
	defer cleanupImageLayout()
	paths := make([]string, 0, len(resources.resources))
	for rel := range resources.resources {
		paths = append(paths, rel)
	}
	sort.Strings(paths)

	layers := make([]ocispec.Descriptor, 0, len(paths))
	for _, rel := range paths {
		resource := resources.resources[rel]
		descriptor, reader, err := componentResourceDescriptor(resource)
		if err != nil {
			return nil, fmt.Errorf("unable to read component resource %q: %w", rel, err)
		}
		descriptor.Annotations = map[string]string{
			ocispec.AnnotationTitle:                     rel,
			layout.ComponentResourceMountPathAnnotation: rel,
		}
		exists, err := store.Exists(ctx, descriptor)
		if err != nil {
			return nil, fmt.Errorf("unable to check component resource %q: %w", rel, err)
		}
		if !exists {
			err = store.Push(ctx, descriptor, reader)
		}
		closeErr := reader.Close()
		if err != nil {
			return nil, fmt.Errorf("unable to stage component resource %q: %w", rel, err)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("unable to close component resource %q: %w", rel, closeErr)
		}
		layers = append(layers, descriptor)
	}
	return layers, nil
}

// componentResourceDescriptor creates a descriptor and a fresh reader for a component resource.
// File-backed resources are hashed and staged as streams so large component artifacts are never
// retained in process memory.
func componentResourceDescriptor(resource componentResource) (ocispec.Descriptor, io.ReadCloser, error) {
	if resource.contents != nil {
		return content.NewDescriptorFromBytes(componentLayerMediaType, resource.contents), io.NopCloser(bytes.NewReader(resource.contents)), nil
	}

	file, err := os.Open(resource.sourcePath)
	if err != nil {
		return ocispec.Descriptor{}, nil, err
	}
	digestValue, digestErr := digest.FromReader(file)
	closeErr := file.Close()
	if err := errors.Join(digestErr, closeErr); err != nil {
		return ocispec.Descriptor{}, nil, err
	}
	info, err := os.Stat(resource.sourcePath)
	if err != nil {
		return ocispec.Descriptor{}, nil, err
	}
	reader, err := os.Open(resource.sourcePath)
	if err != nil {
		return ocispec.Descriptor{}, nil, err
	}
	return ocispec.Descriptor{
		MediaType: componentLayerMediaType,
		Digest:    digestValue,
		Size:      info.Size(),
	}, reader, nil
}

// addComponentImageLayout expands image archives into the OCI layout used by regular packages.
// The layout is included as artifact layers rather than preserving the source archive itself. An
// empty architecture preserves every image platform; a selector architecture retains only that platform.
func addComponentImageLayout(ctx context.Context, archives []v1beta1.ImageArchive, architecture string, resources map[string]componentResource) (_ func(), err error) {
	if len(archives) == 0 {
		return func() {}, nil
	}

	tempDir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
	if err != nil {
		return nil, fmt.Errorf("unable to create image layout: %w", err)
	}
	cleanup := func() {
		if err := os.RemoveAll(tempDir); err != nil {
			logger.From(ctx).Warn("unable to remove component image layout", "path", tempDir, "error", err)
		}
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()

	imageDir := filepath.Join(tempDir, layout.ImagesDir)
	for _, archive := range archives {
		imageArchive := api.ImageArchive{Path: archive.Path}
		for _, image := range archive.Images {
			imageArchive.Images = append(imageArchive.Images, api.ArchiveImage{Name: image.Name, ID: image.ID})
		}
		_, err := images.Unpack(ctx, imageArchive, imageDir, architecture)
		if err != nil {
			return nil, fmt.Errorf("unable to unpack image archive %q: %w", archive.Path, err)
		}
	}
	if err := utils.SortImagesIndex(imageDir); err != nil {
		return nil, fmt.Errorf("unable to sort component image layout: %w", err)
	}

	err = filepath.WalkDir(imageDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(tempDir, path)
		if err != nil {
			return err
		}
		resources[filepath.ToSlash(rel)] = componentResource{sourcePath: path}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cleanup, nil
}

func componentReference(destination oci.Reference, component v1beta1.ComponentConfig) (oci.Reference, error) {
	tag := component.Metadata.Version
	if component.Variant.Flavor != "" {
		tag += "-" + component.Variant.Flavor
	}
	return oci.ParseReference(fmt.Sprintf("%s/%s:%s", destination.Registry, path.Join(destination.Repository, component.Metadata.Name), tag))
}
