// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	orasv3 "github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content/file"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	legacyoci "github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // The deprecated SDK signatures expose the original OCI types.
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	ociDirectory "oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote/auth"
)

// RemoteClientOptions configures Zarf's OCI remote client.
//
// Deprecated: Use [RemoteClientOptionsV2].
type RemoteClientOptions struct {
	// CachePath stores OCI layers locally when non-empty.
	CachePath string
	// CredentialFunc supplies registry credentials.
	// If nil, the Docker credential store is used instead.
	CredentialFunc auth.CredentialFunc
	// Transport configures HTTP transport behavior such as proxies and mTLS.
	// It is cloned before use and is never modified.
	Transport *http.Transport
	types.RemoteOptions
	// RegistryTLS supplies trust roots and a client identity for this registry's HTTPS origin.
	// When set, the registry is always accessed over HTTPS.
	RegistryTLS *pki.GeneratedPKI
}

// Remote is a wrapper around the Oras remote repository with zarf specific functions
//
// Deprecated: Use [RemoteV2].
type Remote struct {
	*legacyoci.OrasRemote
}

// NewRemote returns an ORAS remote repository configured with Zarf's
// cache, credential, and transport options.
//
// Deprecated: Use [NewRemoteV2] with a [ref.Reference].
//
// TODO: remove after v1.5.0
func NewRemote(ctx context.Context, url string, platform ocispec.Platform, options RemoteClientOptions) (*Remote, error) {
	modifiers := []legacyoci.Modifier{
		legacyoci.WithLogger(logger.From(ctx)),
		legacyoci.WithUserAgent("zarf/" + config.CLIVersion),
		legacyoci.WithInsecureSkipVerify(options.InsecureSkipTLSVerify),
		legacyoci.WithRegistryTLS(options.RegistryTLS),
	}
	if options.CredentialFunc != nil {
		modifiers = append(modifiers, legacyoci.WithCredentialFunc(options.CredentialFunc))
	}
	if options.Transport != nil {
		modifiers = append(modifiers, legacyoci.WithTransport(options.Transport))
	}
	if options.CachePath != "" {
		cacheModifier, err := GetOCICacheModifier(options.CachePath)
		if err != nil {
			return nil, err
		}
		modifiers = append(modifiers, cacheModifier)
	}

	orasRemote, err := legacyoci.NewOrasRemote(url, platform, modifiers...)
	if err != nil {
		return nil, err
	}
	remote := &Remote{orasRemote}

	// Negotiate only for registries without explicit TLS settings and after normalizing the registry name.
	if options.PlainHTTP && options.RegistryTLS == nil {
		probeOptions := ocischeme.ProbeOptions{
			InsecureSkipTLSVerify: options.InsecureSkipTLSVerify,
		}
		if options.Transport != nil {
			probeOptions.Transport = transportForProbe(options.Transport, options.InsecureSkipTLSVerify)
		}
		plainHTTP, err := ocischeme.From(ctx).UsePlainHTTP(ctx, remote.Repo().Reference.Registry, probeOptions)
		if err != nil {
			return nil, fmt.Errorf("could not resolve registry transport: %w", err)
		}
		remote.Repo().PlainHTTP = plainHTTP
	}

	return remote, nil
}

// GetOCICacheModifier returns a [legacyoci.WithCache] modifier for the Zarf cache path.
//
// Deprecated: Use [oci.WithCacheDir].
//
// TODO: remove after v1.5.0
func GetOCICacheModifier(cachePath string) (legacyoci.Modifier, error) {
	ociCache, err := ociDirectory.NewStorage(filepath.Join(cachePath, ImageCacheDirectory))
	if err != nil {
		return nil, err
	}
	return legacyoci.WithCache(ociCache), nil
}

// PushPackage publishes the zarf package to the remote repository.
//
// Deprecated: Use [RemoteV2.PushPackage].
//
// TODO: remove after v1.5.0
func (r *Remote) PushPackage(ctx context.Context, pkgLayout *layout.PackageLayout, opts PublishOptions) (_ ocispec.Descriptor, err error) {
	l := logger.From(ctx)

	start := time.Now()
	if opts.OCIConcurrency == 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	if !pkgLayout.IsPushable() {
		return ocispec.Descriptor{}, fmt.Errorf("package layout is not pushable; manifest cache must be computed before publishing")
	}

	copyOpts := r.OrasRemote.GetDefaultCopyOpts()
	copyOpts.Concurrency = opts.OCIConcurrency
	// log the manifest descriptor size to monitor for any reported errors >4mb
	manifestDesc, err := pkgLayout.Resolve(ctx, pkgLayout.Digest())
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolving package manifest: %w", err)
	}

	totalSize := pkgLayout.TotalSize()
	l.Info("pushing package to registry", "destination", r.Repo().Reference.String(),
		"architecture", pkgLayout.Definition().Build.Architecture,
		"size", utils.ByteFormat(float64(totalSize), 2),
		"manifestSize", utils.ByteFormat(float64(manifestDesc.Size), 2))

	report := oci.DefaultReport(r.Log(), "package publish in progress", r.Repo().Reference.String())
	err = Retry(ctx, opts.Retries, func() error {
		// Copy the manifest and its dependencies without tagging
		// UpdateIndex publishes the index under the destination tag
		if err := oci.WithCopyProgress(ctx, r.Repo(), totalSize, report, func(target orasv3.Target) error {
			return oras.CopyGraph(ctx, pkgLayout, target, manifestDesc, copyOpts.CopyGraphOptions)
		}); err != nil {
			return err
		}

		return r.OrasRemote.UpdateIndex(ctx, r.Repo().Reference.Reference, manifestDesc)
	},
	)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("publish failed: %w", err)
	}

	l.Info("completed package publish", "destination", r.Repo().Reference.String(),
		"duration", time.Since(start).Round(100*time.Millisecond))

	return manifestDesc, nil
}

// CopyPackage copies a zarf package from one OCI registry to another using ORAS with retry.
//
// Deprecated: Use [CopyPackageV2].
//
// TODO: remove after v1.5.0
func CopyPackage(ctx context.Context, src *Remote, dst *Remote, opts PublishOptions) (err error) {
	if opts.OCIConcurrency <= 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	// Resolve the root digest of the source package (manifest or index)
	srcRoot, err := src.ResolveRoot(ctx)
	if err != nil {
		return err
	}
	srcRef := srcRoot.Digest.String()

	copyOpts := dst.OrasRemote.GetDefaultCopyOpts()
	copyOpts.Concurrency = opts.OCIConcurrency

	tag := src.Repo().Reference.Reference // keep the source tag on the destination
	if opts.Tag != "" {
		tag = opts.Tag
	}

	err = Retry(ctx, opts.Retries,
		func() error {
			logger.From(ctx).Info("copying package",
				"src", src.Repo().Reference.String(),
				"dst", dst.Repo().Reference.String(),
				"ref", srcRef,
			)

			source := src.Repo()      // implements oras.ReadOnlyTarget
			destination := dst.Repo() // implements oras.Target

			// 1) Copy by digest from source → destination
			publishedDesc, copyErr := oras.Copy(ctx, source, srcRef, destination, "", copyOpts)
			if copyErr != nil {
				return copyErr
			}

			// 2) Update/tag the destination index to the source tag
			return dst.OrasRemote.UpdateIndex(ctx, tag, publishedDesc)
		},
	)
	if err != nil {
		return fmt.Errorf("copy failed after retries: %w", err)
	}

	logger.From(ctx).Info("package copied successfully",
		"source", src.Repo().Reference.String(),
		"destination", dst.Repo().Reference.String(),
		"tag", tag,
	)
	return nil
}

// PullPackage pulls the selected layers into destinationDir.
//
// Deprecated: Use [RemoteV2.PullPackage].
//
// TODO: remove after v1.5.0
func (r *Remote) PullPackage(ctx context.Context, destinationDir string, concurrency int, layersToPull ...ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	ref := r.Repo().Reference.String()
	l := r.Log()
	return pullPackage(ctx, l, ref, destinationDir, layersToPull, func(dst *file.Store, _ *os.Root) ([]ocispec.Descriptor, error) {
		if concurrency == 0 {
			concurrency = DefaultConcurrency
		}
		copyOpts := r.GetDefaultCopyOpts()
		copyOpts.Concurrency = concurrency
		report := oci.DefaultReport(l, "package pull in progress", ref)
		err := oci.WithCopyProgress(ctx, dst, spec.SumDescsSize(layersToPull), report, func(target orasv3.Target) error {
			return r.CopyToTarget(ctx, layersToPull, target, copyOpts)
		})
		return nil, err
	})
}

func unwrapLegacyManifest(root *legacyoci.Manifest) *ocispec.Manifest {
	if root == nil {
		return nil
	}
	return &root.Manifest
}

// FetchZarfYAML reads the package definition from root.
//
// Deprecated: Use [FetchPackageDefinition].
//
// TODO: remove after v1.5.0
func FetchZarfYAML(ctx context.Context, root *legacyoci.Manifest, fetcher content.Fetcher) (api.Package, error) {
	pkg, err := FetchPackageDefinition(ctx, unwrapLegacyManifest(root), fetcher)
	return pkg, ocicompat.WithLegacyErrors(err)
}

// FetchZarfYAML reads the package definition from the remote.
//
// Deprecated: Use [RemoteV2.FetchZarfYAML].
//
// TODO: remove after v1.5.0
func (r *Remote) FetchZarfYAML(ctx context.Context) (api.Package, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return api.Package{}, err
	}
	return FetchZarfYAML(ctx, root, r)
}

// FetchImagesIndex reads the package's image index.
//
// Deprecated: Use [RemoteV2.FetchImagesIndex].
//
// TODO: remove after v1.5.0
func (r *Remote) FetchImagesIndex(ctx context.Context) (*ocispec.Index, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return legacyoci.FetchJSONFile[*ocispec.Index](ctx, r, root, layout.IndexPath)
}

// AssembleLayers returns the descriptors for the requested resources.
//
// Deprecated: Use [AssemblePackageLayers].
//
// TODO: remove after v1.5.0
func AssembleLayers(ctx context.Context, root *legacyoci.Manifest, fetcher content.Fetcher, selection LayerSelection) ([]ocispec.Descriptor, error) {
	layers, err := AssemblePackageLayers(ctx, unwrapLegacyManifest(root), fetcher, selection)
	return layers, ocicompat.WithLegacyErrors(err)
}

// LayersFromComponents returns descriptors and image references for the requested components.
//
// Deprecated: Use [PackageLayersFromComponents].
//
// TODO: remove after v1.5.0
func LayersFromComponents(root *legacyoci.Manifest, pkg api.Package, requestedComponents []api.Component) ([]ocispec.Descriptor, map[string]bool, error) {
	layers, images, err := PackageLayersFromComponents(unwrapLegacyManifest(root), pkg, requestedComponents)
	return layers, images, ocicompat.WithLegacyErrors(err)
}

// LayersFromImages returns the descriptors for the selected images.
//
// Deprecated: Use [PackageLayersFromImages].
//
// TODO: remove after v1.5.0
func LayersFromImages(ctx context.Context, root *legacyoci.Manifest, fetcher content.Fetcher, imageList map[string]bool) ([]ocispec.Descriptor, error) {
	layers, err := PackageLayersFromImages(ctx, unwrapLegacyManifest(root), fetcher, imageList)
	return layers, ocicompat.WithLegacyErrors(err)
}

// AssembleLayers lists the layers for the requested package resources.
//
// Deprecated: Use [RemoteV2.AssembleLayers].
//
// TODO: remove after v1.5.0
func (r *Remote) AssembleLayers(ctx context.Context, selection LayerSelection) ([]ocispec.Descriptor, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return AssembleLayers(ctx, root, r, selection)
}

// LayersFromComponents lists the layers and image references of selected components.
//
// Deprecated: Use [RemoteV2.LayersFromComponents].
//
// TODO: remove after v1.5.0
func (r *Remote) LayersFromComponents(ctx context.Context, pkg api.Package, requestedComponents []api.Component) ([]ocispec.Descriptor, map[string]bool, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return []ocispec.Descriptor{}, map[string]bool{}, err
	}
	return LayersFromComponents(root, pkg, requestedComponents)
}

// LayersFromImages lists the layers for selected images.
//
// Deprecated: Use [RemoteV2.LayersFromImages].
//
// TODO: remove after v1.5.0
func (r *Remote) LayersFromImages(ctx context.Context, imageList map[string]bool) ([]ocispec.Descriptor, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return []ocispec.Descriptor{}, err
	}
	return LayersFromImages(ctx, root, r, imageList)
}

// ReferenceFromMetadata builds a package reference from its metadata.
//
// Deprecated: Use [PackageReference].
//
// TODO: remove after v1.5.0
func ReferenceFromMetadata(registryLocation string, pkg api.Package) (registry.Reference, error) {
	return ReferenceFromMetadataWithOptions(registryLocation, pkg, ReferenceFromMetadataOptions{})
}

// ReferenceFromMetadataWithOptions builds a package reference with optional overrides.
//
// Deprecated: Use [PackageReference].
//
// TODO: remove after v1.5.0
func ReferenceFromMetadataWithOptions(registryLocation string, pkg api.Package, opts ReferenceFromMetadataOptions) (registry.Reference, error) {
	destination, err := ref.ParseNamespace(registryLocation)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(fmt.Errorf("invalid publishing destination: %w", err))
	}
	ref, err := PackageReference(destination, pkg, opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}
