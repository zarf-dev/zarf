// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content/file"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // The deprecated SDK signatures expose the original OCI types.
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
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
// Deprecated: As of Zarf v1.2.0, use [RemoteClientOptionsV2].
// This type is eligible for removal starting in Zarf v1.6.0.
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
// Deprecated: As of Zarf v1.2.0, use [RemoteV2].
// This type is eligible for removal starting in Zarf v1.6.0.
type Remote struct {
	*oci.OrasRemote
}

// NewRemote returns an ORAS remote repository configured with Zarf's
// cache, credential, and transport options.
//
// Deprecated: As of Zarf v1.2.0, use [NewRemoteV2] with an ociref.Reference.
// This function is eligible for removal starting in Zarf v1.6.0.
func NewRemote(ctx context.Context, url string, platform ocispec.Platform, options RemoteClientOptions) (*Remote, error) {
	modifiers := []oci.Modifier{
		oci.WithLogger(logger.From(ctx)),
		oci.WithUserAgent("zarf/" + config.CLIVersion),
		oci.WithInsecureSkipVerify(options.InsecureSkipTLSVerify),
		oci.WithRegistryTLS(options.RegistryTLS),
	}
	if options.CredentialFunc != nil {
		modifiers = append(modifiers, oci.WithCredentialFunc(options.CredentialFunc))
	}
	if options.Transport != nil {
		modifiers = append(modifiers, oci.WithTransport(options.Transport))
	}
	if options.CachePath != "" {
		cacheModifier, err := GetOCICacheModifier(options.CachePath)
		if err != nil {
			return nil, err
		}
		modifiers = append(modifiers, cacheModifier)
	}

	orasRemote, err := oci.NewOrasRemote(url, platform, modifiers...)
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

// GetOCICacheModifier takes in a Zarf cachePath and uses it to return an oci.WithCache modifier
//
// Deprecated: As of Zarf v1.2.0, use ociv2.WithCacheDir.
// This function is eligible for removal starting in Zarf v1.6.0.
func GetOCICacheModifier(cachePath string) (oci.Modifier, error) {
	ociCache, err := ociDirectory.NewStorage(filepath.Join(cachePath, ImageCacheDirectory))
	if err != nil {
		return nil, err
	}
	return oci.WithCache(ociCache), nil
}

// PushPackage publishes the zarf package to the remote repository.
//
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.PushPackage].
// This method is eligible for removal starting in Zarf v1.6.0.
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

	err = Retry(ctx, opts.Retries, func() error {
		trackedRemote := ociv2.NewTrackedTarget(
			r.Repo(),
			totalSize,
			ociv2.DefaultReport(r.Log(), "package publish in progress", r.Repo().Reference.String()),
		)
		trackedRemote.StartReporting(ctx)
		defer trackedRemote.StopReporting()

		// Copy the manifest and its dependencies without tagging
		// UpdateIndex publishes the index under the destination tag
		if err := oras.CopyGraph(ctx, pkgLayout, trackedRemote, manifestDesc, copyOpts.CopyGraphOptions); err != nil {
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
// Deprecated: As of Zarf v1.2.0, use [CopyPackageV2].
// This function is eligible for removal starting in Zarf v1.6.0.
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
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.PullPackage].
// This method is eligible for removal starting in Zarf v1.6.0.
func (r *Remote) PullPackage(ctx context.Context, destinationDir string, concurrency int, layersToPull ...ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	ref := r.Repo().Reference.String()
	return pullPackage(ctx, ref, r.Log(), destinationDir, layersToPull, func(dst *file.Store) error {
		if concurrency == 0 {
			concurrency = DefaultConcurrency
		}
		copyOpts := r.GetDefaultCopyOpts()
		copyOpts.Concurrency = concurrency
		tracked := ociv2.NewTrackedTarget(dst, ociv2.SumDescsSize(layersToPull), ociv2.DefaultReport(r.Log(), "package pull in progress", ref))
		tracked.StartReporting(ctx)
		defer tracked.StopReporting()
		return r.CopyToTarget(ctx, layersToPull, tracked.CopyTarget(), copyOpts)
	})
}

// FetchZarfYAML reads the package definition from root.
//
// Deprecated: As of Zarf v1.2.0, use [FetchPackageDefinition].
// This function is eligible for removal starting in Zarf v1.6.0.
func FetchZarfYAML(ctx context.Context, root *oci.Manifest, fetcher content.Fetcher) (api.Package, error) {
	pkg, err := FetchPackageDefinition(ctx, (*ociv2.Manifest)(root), fetcher)
	return pkg, ocicompat.WithLegacyErrors(err)
}

// FetchZarfYAML reads the package definition from the remote.
//
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.FetchZarfYAML].
// This method is eligible for removal starting in Zarf v1.6.0.
func (r *Remote) FetchZarfYAML(ctx context.Context) (api.Package, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return api.Package{}, err
	}
	return FetchZarfYAML(ctx, root, r)
}

// FetchImagesIndex reads the package's image index.
//
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.FetchImagesIndex].
// This method is eligible for removal starting in Zarf v1.6.0.
func (r *Remote) FetchImagesIndex(ctx context.Context) (*ocispec.Index, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return oci.FetchJSONFile[*ocispec.Index](ctx, r, root, layout.IndexPath)
}

// AssembleLayers returns the descriptors for the requested resources.
//
// Deprecated: As of Zarf v1.2.0, use [AssemblePackageLayers].
// This function is eligible for removal starting in Zarf v1.6.0.
func AssembleLayers(ctx context.Context, root *oci.Manifest, fetcher content.Fetcher, selection LayerSelection) ([]ocispec.Descriptor, error) {
	layers, err := AssemblePackageLayers(ctx, (*ociv2.Manifest)(root), fetcher, selection)
	return layers, ocicompat.WithLegacyErrors(err)
}

// LayersFromComponents returns descriptors and image references for the requested components.
//
// Deprecated: As of Zarf v1.2.0, use [PackageLayersFromComponents].
// This function is eligible for removal starting in Zarf v1.6.0.
func LayersFromComponents(root *oci.Manifest, pkg api.Package, requestedComponents []api.Component) ([]ocispec.Descriptor, map[string]bool, error) {
	layers, images, err := PackageLayersFromComponents((*ociv2.Manifest)(root), pkg, requestedComponents)
	return layers, images, ocicompat.WithLegacyErrors(err)
}

// LayersFromImages returns the descriptors for the selected images.
//
// Deprecated: As of Zarf v1.2.0, use [PackageLayersFromImages].
// This function is eligible for removal starting in Zarf v1.6.0.
func LayersFromImages(ctx context.Context, root *oci.Manifest, fetcher content.Fetcher, imageList map[string]bool) ([]ocispec.Descriptor, error) {
	layers, err := PackageLayersFromImages(ctx, (*ociv2.Manifest)(root), fetcher, imageList)
	return layers, ocicompat.WithLegacyErrors(err)
}

// AssembleLayers lists the layers for the requested package resources.
//
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.AssembleLayers].
// This method is eligible for removal starting in Zarf v1.6.0.
func (r *Remote) AssembleLayers(ctx context.Context, selection LayerSelection) ([]ocispec.Descriptor, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return AssembleLayers(ctx, root, r, selection)
}

// LayersFromComponents lists the layers and image references of selected components.
//
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.LayersFromComponents].
// This method is eligible for removal starting in Zarf v1.6.0.
func (r *Remote) LayersFromComponents(ctx context.Context, pkg api.Package, requestedComponents []api.Component) ([]ocispec.Descriptor, map[string]bool, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return []ocispec.Descriptor{}, map[string]bool{}, err
	}
	return LayersFromComponents(root, pkg, requestedComponents)
}

// LayersFromImages lists the layers for selected images.
//
// Deprecated: As of Zarf v1.2.0, use [RemoteV2.LayersFromImages].
// This method is eligible for removal starting in Zarf v1.6.0.
func (r *Remote) LayersFromImages(ctx context.Context, imageList map[string]bool) ([]ocispec.Descriptor, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return []ocispec.Descriptor{}, err
	}
	return LayersFromImages(ctx, root, r, imageList)
}

// ReferenceFromMetadata builds a package reference from its metadata.
//
// Deprecated: As of Zarf v1.2.0, use [PackageReference].
// This function is eligible for removal starting in Zarf v1.6.0.
func ReferenceFromMetadata(registryLocation string, pkg api.Package) (registry.Reference, error) {
	ref, err := PackageReference(registryLocation, pkg)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}

// ReferenceFromMetadataWithOptions builds a package reference with optional overrides.
//
// Deprecated: As of Zarf v1.2.0, use [PackageReferenceWithOptions].
// This function is eligible for removal starting in Zarf v1.6.0.
func ReferenceFromMetadataWithOptions(registryLocation string, pkg api.Package, opts ReferenceFromMetadataOptions) (registry.Reference, error) {
	ref, err := PackageReferenceWithOptions(registryLocation, pkg, opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}
