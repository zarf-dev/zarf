// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	internalv1alpha1 "github.com/zarf-dev/zarf/src/internal/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/types"

	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/packager/assemble"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/packager/load"
	"oras.land/oras-go/v2/registry"
)

const defaultPublishRetries = 1

// PublishFromOCIOptions configures copying a package between OCI repositories.
type PublishFromOCIOptions struct {
	// OCIConcurrency configures the amount of layers to push in parallel
	OCIConcurrency int
	// Architecture is the architecture we are publishing to
	Architecture string
	// Retries is the number of times to retry a failed push
	Retries int
	// RemoteOptions configures transport policy for both registries.
	types.RemoteOptions
	// SourceRegistryTLS configures TLS for the source registry.
	SourceRegistryTLS *pki.GeneratedPKI
	// DestinationRegistryTLS configures TLS for the destination registry.
	DestinationRegistryTLS *pki.GeneratedPKI
	// Verification configures source verification before copying. A nil value skips it.
	Verification *CopyPackageVerificationOptions
}

// CopyPackageVerificationOptions controls verification of the source package before an OCI copy.
// FIXME: probably shouldn't be a struct
type CopyPackageVerificationOptions struct {
	// Strategy controls signature verification and defaults to layout.VerifyIfPossible.
	Strategy layout.VerificationStrategy
	// VerifyBlobOptions configures the signer and trust settings.
	VerifyBlobOptions *signing.VerifyBlobOptions
	// CachePath is used to cache OCI layers fetched during verification.
	CachePath string
}

// CopyPackageToRegistry copies a package between OCI repositories. It publishes
// under the destination selector when present, then falls back to the source tag
// or digest. With verification enabled, only the selected platform is copied, and
// an index referenced by digest alone requires a destination tag or platform digest.
// Without verification, a destination digest preserves the complete source graph
// and must match its root digest.
func CopyPackageToRegistry(ctx context.Context, src ref.Reference, dst ref.Reference, opts PublishFromOCIOptions) (err error) {
	l := logger.From(ctx)
	start := time.Now()

	// disallow infinite or negative
	if opts.Retries <= 0 {
		if opts.Retries < 0 {
			return fmt.Errorf("retries cannot be negative")
		}
		l.Debug("retries set to default", "retries", defaultPublishRetries)
		opts.Retries = defaultPublishRetries
	}

	if err := src.Validate(); err != nil {
		return fmt.Errorf("failed to validate source registry: %w", err)
	}

	if err := dst.Validate(); err != nil {
		return fmt.Errorf("failed to validate destination registry: %w", err)
	}

	srcParts := strings.Split(src.Repository(), "/")
	srcPackageName := srcParts[len(srcParts)-1]

	dstParts := strings.Split(dst.Repository(), "/")
	dstPackageName := dstParts[len(dstParts)-1]

	if srcPackageName != dstPackageName {
		return fmt.Errorf("source and destination repositories must have the same name")
	}

	arch := helpers.ResolveArch(opts.Architecture)
	if verification := opts.Verification; verification != nil && verification.Strategy != layout.VerifyNever {
		pkg, err := LoadPackage(ctx, helpers.OCIURLPrefix+src.String(), LoadOptions{
			Architecture:         arch,
			CachePath:            verification.CachePath,
			LayerSelection:       &zoci.LayerSelection{},
			OCIConcurrency:       opts.OCIConcurrency,
			RegistryTLS:          opts.SourceRegistryTLS,
			RemoteOptions:        opts.RemoteOptions,
			VerificationStrategy: verification.Strategy,
			VerifyBlobOptions:    verification.VerifyBlobOptions,
		})
		if err != nil {
			return fmt.Errorf("unable to verify source package: %w", err)
		}
		verifiedDigest := pkg.Digest()
		if err := pkg.Cleanup(); err != nil {
			return fmt.Errorf("unable to clean up source package: %w", err)
		}

		// FIXME: unsure if I'll keep
		if dst.GetReference() == "" && src.Tag() == "" && src.Digest() != verifiedDigest {
			return errors.New("publishing a verified platform from an OCI index referenced by digest requires a destination tag or platform digest")
		}
		// A source tag may move between verification and copying.
		src, err = ref.NewReference(src.Registry(), src.Repository(), src.Tag(), verifiedDigest)
		if err != nil {
			return fmt.Errorf("unable to pin verified source package: %w", err)
		}
	}
	p := zoci.PlatformForArch(arch)

	// Set up remote repo clients.
	srcRemote, err := zoci.NewRemote(ctx, src, p, zoci.RemoteClientOptions{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.SourceRegistryTLS,
	})
	if err != nil {
		return fmt.Errorf("could not instantiate source remote: %w", err)
	}
	dstRemote, err := zoci.NewRemote(ctx, dst, p, zoci.RemoteClientOptions{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.DestinationRegistryTLS,
	})
	if err != nil {
		return fmt.Errorf("could not instantiate destination remote: %w", err)
	}

	publishOptions := zoci.PublishOptions{
		OCIConcurrency: opts.OCIConcurrency,
		Retries:        opts.Retries,
	}

	// Execute copy
	err = zoci.CopyPackage(ctx, srcRemote, dstRemote, publishOptions)
	if err != nil {
		return fmt.Errorf("could not copy package: %w", err)
	}

	l.Debug("publisher2.PublishOCI done", "duration", time.Since(start))
	return nil
}

// PublishFromOCI copies a package between OCI registries.
//
// Deprecated: Use [CopyPackageToRegistry] with ref.Reference.
//
// TODO: Delete on or after v1.6.0.
func PublishFromOCI(ctx context.Context, src, dst registry.Reference, opts PublishFromOCIOptions) error {
	source, err := ocicompat.FromLegacy(src)
	if err != nil {
		return ocicompat.WithLegacyErrors(fmt.Errorf("failed to validate source registry: %w", err))
	}
	destination, err := ocicompat.FromLegacy(dst)
	if err != nil {
		return ocicompat.WithLegacyErrors(fmt.Errorf("failed to validate destination registry: %w", err))
	}
	return ocicompat.WithLegacyErrors(CopyPackageToRegistry(ctx, source, destination, opts))
}

// PublishPackageOptions declares the parameters to publish a package.
type PublishPackageOptions struct {
	// OCIConcurrency configures the amount of layers to push in parallel
	OCIConcurrency int
	// Retries specifies the number of retries to use
	Retries int
	types.RemoteOptions
	// RegistryTLS configures TLS for the destination registry.
	RegistryTLS *pki.GeneratedPKI
	// Tag is an optional tag for the OCI reference separate from the package metadata.version
	Tag string
}

// PublishResult identifies the package published to a registry.
type PublishResult struct {
	// Reference is the tagged registry reference for the published package.
	Reference ref.Reference
}

// PublishPackageToRegistry publishes a package layout as an OCI artifact.
// dst identifies a registry or namespace. The returned artifact reference is
// derived from the package metadata and any tag override in opts.
func PublishPackageToRegistry(ctx context.Context, pkgLayout *layout.PackageLayout, dst ref.Namespace, opts PublishPackageOptions) (PublishResult, error) {
	l := logger.From(ctx)

	// disallow infinite or negative
	if opts.Retries <= 0 {
		if opts.Retries < 0 {
			return PublishResult{}, fmt.Errorf("retries cannot be negative")
		}
		l.Debug("retries set to default", "retries", defaultPublishRetries)
		opts.Retries = defaultPublishRetries
	}

	// Validate inputs
	l.Debug("validating PublishOpts")
	if err := dst.Validate(); err != nil {
		return PublishResult{}, fmt.Errorf("invalid publishing destination: %w", err)
	}
	if pkgLayout == nil {
		return PublishResult{}, fmt.Errorf("package layout must be specified")
	}

	internalv1alpha1.WarnIfDeprecated(ctx, pkgLayout.Definition())

	referenceOptions := zoci.ReferenceFromMetadataOptions{
		Tag: opts.Tag,
	}
	// Build Reference for remote from registry location and pkg
	pkgRef, err := zoci.ReferenceFromMetadata(dst, pkgLayout.Definition(), referenceOptions)
	if err != nil {
		return PublishResult{}, err
	}

	if err := pushPackageToRegistry(ctx, pkgLayout, pkgRef, opts.OCIConcurrency, opts.Retries, zoci.RemoteClientOptions{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.RegistryTLS,
	}); err != nil {
		return PublishResult{}, err
	}

	return PublishResult{Reference: pkgRef}, nil
}

// PublishPackage publishes a package to a registry namespace.
//
// Deprecated: Use [PublishPackageToRegistry] with ref.Namespace.
//
// TODO: Delete on or after v1.6.0.
func PublishPackage(ctx context.Context, pkgLayout *layout.PackageLayout, dst registry.Reference, opts PublishPackageOptions) (registry.Reference, error) {
	destination, err := ocicompat.NamespaceFromLegacy(dst)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(err)
	}
	published, err := PublishPackageToRegistry(ctx, pkgLayout, destination, opts)
	return ocicompat.ToLegacy(published.Reference), ocicompat.WithLegacyErrors(err)
}

// PublishSkeletonOptions declares the parameters to publish a skeleton package.
type PublishSkeletonOptions struct {
	// Architecture selects package components, falling back to metadata and then the host.
	Architecture string
	// OCIConcurrency configures the amount of layers to push in parallel
	OCIConcurrency int
	// CachePath is used to cache layers from skeleton package pulls
	CachePath string
	// Flavor specifies the flavor to use
	Flavor string
	// Retries specifies the number of retries to use
	Retries int
	// SkipVersionCheck skips version requirement validation
	SkipVersionCheck bool
	// WithBuildMachineInfo controls whether to include build machine information (hostname and username) in the package metadata
	WithBuildMachineInfo bool
	// RemoteOptions configures transport policy for sources and the destination.
	types.RemoteOptions
	// DestinationRegistryTLS configures TLS for the output registry.
	DestinationRegistryTLS *pki.GeneratedPKI
	// Tag is an optional tag for the OCI reference separate from the package metadata.version
	Tag string
}

// PublishSkeletonToRegistry publishes a v1alpha1 skeleton to a registry or namespace
// and returns the reference built from the package metadata and any tag override.
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
func PublishSkeletonToRegistry(ctx context.Context, path string, destination ref.Namespace, opts PublishSkeletonOptions) (_ ref.Reference, err error) {
	l := logger.From(ctx)

	// disallow infinite or negative
	if opts.Retries <= 0 {
		if opts.Retries < 0 {
			return ref.Reference{}, fmt.Errorf("retries cannot be negative")
		}
		l.Debug("retries set to default", "retries", defaultPublishRetries)
		opts.Retries = defaultPublishRetries
	}

	// Validate inputs
	l.Debug("validating PublishOpts")
	if err := destination.Validate(); err != nil {
		return ref.Reference{}, fmt.Errorf("invalid publishing destination: %w", err)
	}
	if path == "" {
		return ref.Reference{}, fmt.Errorf("path must be specified")
	}

	cachePath, err := utils.ResolveCachePath(opts.CachePath)
	if err != nil {
		return ref.Reference{}, err
	}
	opts.CachePath = cachePath

	// Load package layout
	l.Info("loading skeleton package", "path", path)
	loaded, err := load.Package(ctx, path, load.PackageOptions{
		DefinitionOptions: load.DefinitionOptions{
			Architecture:     opts.Architecture,
			CachePath:        opts.CachePath,
			Flavor:           opts.Flavor,
			SkipVersionCheck: opts.SkipVersionCheck,
			RemoteOptions:    opts.RemoteOptions,
		},
	})
	if err != nil {
		return ref.Reference{}, err
	}
	defer func() {
		err = errors.Join(err, loaded.Close())
	}()
	pkg := loaded.Definition
	internalv1alpha1.WarnAuthorIfDeprecated(ctx, pkg)
	for _, comp := range pkg.Components {
		if comp.ImageArchives != nil {
			return ref.Reference{}, fmt.Errorf("cannot publish skeleton package with image archives")
		}
	}
	// Create skeleton buildpath
	createOpts := assemble.AssembleSkeletonOptions{
		Flavor:               opts.Flavor,
		WithBuildMachineInfo: opts.WithBuildMachineInfo,
	}
	pkgLayout, err := assemble.AssembleSkeleton(ctx, loaded, createOpts)
	if err != nil {
		return ref.Reference{}, fmt.Errorf("unable to create skeleton: %w", err)
	}
	referenceOptions := zoci.ReferenceFromMetadataOptions{
		Tag: opts.Tag,
	}
	// Build Reference for remote from registry location and pkg
	pkgRef, err := zoci.ReferenceFromMetadata(destination, pkgLayout.Definition(), referenceOptions)
	if err != nil {
		return ref.Reference{}, err
	}
	err = pushPackageToRegistry(ctx, pkgLayout, pkgRef, opts.OCIConcurrency, opts.Retries, zoci.RemoteClientOptions{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.DestinationRegistryTLS,
	})
	if err != nil {
		return ref.Reference{}, err
	}
	return pkgRef, nil
}

// PublishSkeleton publishes a v1alpha1 skeleton to a registry namespace.
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
// Use [PublishSkeletonToRegistry] to publish to a ref.Namespace.
//
// TODO: Delete on or after v1.6.0.
func PublishSkeleton(ctx context.Context, path string, ref registry.Reference, opts PublishSkeletonOptions) (registry.Reference, error) {
	destination, err := ocicompat.NamespaceFromLegacy(ref)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(err)
	}
	published, err := PublishSkeletonToRegistry(ctx, path, destination, opts)
	return ocicompat.ToLegacy(published), ocicompat.WithLegacyErrors(err)
}

func pushPackageToRegistry(ctx context.Context, layout *layout.PackageLayout, ref ref.Reference, concurrency int, retries int, remoteOpts zoci.RemoteClientOptions) error {
	arch := layout.Definition().Metadata.Architecture
	// Set platform
	platform := zoci.PlatformForArch(arch)

	remote, err := zoci.NewRemote(ctx, ref, platform, remoteOpts)
	if err != nil {
		return fmt.Errorf("could not instantiate remote: %w", err)
	}

	publishOptions := zoci.PublishOptions{
		OCIConcurrency: concurrency,
		Retries:        retries,
	}

	_, err = remote.PushPackage(ctx, layout, publishOptions)
	if err != nil {
		return fmt.Errorf("could not push package: %w", err)
	}

	return nil
}
