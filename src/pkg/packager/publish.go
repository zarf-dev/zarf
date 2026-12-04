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
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/pkg/zoci"
	"github.com/zarf-dev/zarf/src/types"

	"github.com/zarf-dev/zarf/src/pkg/ociref"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
	"github.com/zarf-dev/zarf/src/pkg/packager/assemble"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/packager/load"
)

const defaultPublishRetries = 1

// PublishFromOCIOptions declares the parameters to publish a package.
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
}

// PublishFromReference takes a source and destination registry reference and a PublishFromOCIOpts and copies the package from the source to the destination.
// src and dst are references to the full package ref, e.g. my-registry.com/my-namespace/my-package:0.0.1
// therefore any tag manipulation happens from the calling logic
func PublishFromReference(ctx context.Context, src ociref.Reference, dst ociref.Reference, opts PublishFromOCIOptions) (err error) {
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

	srcParts := strings.Split(src.Repository, "/")
	srcPackageName := srcParts[len(srcParts)-1]

	dstParts := strings.Split(dst.Repository, "/")
	dstPackageName := dstParts[len(dstParts)-1]

	if srcPackageName != dstPackageName {
		return fmt.Errorf("source and destination repositories must have the same name")
	}

	arch := helpers.ResolveArch(opts.Architecture)
	p := ociv2.PlatformForArch(arch)

	// Set up remote repo clients.
	srcRemote, err := zoci.NewRemoteV2(ctx, src, p, zoci.RemoteClientOptionsV2{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.SourceRegistryTLS,
	})
	if err != nil {
		return fmt.Errorf("could not instantiate source remote: %w", err)
	}
	dstRemote, err := zoci.NewRemoteV2(ctx, dst, p, zoci.RemoteClientOptionsV2{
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

	if src.GetReference() != dst.GetReference() {
		publishOptions.Tag = dst.GetReference()
	}

	// Execute copy
	err = zoci.CopyPackageV2(ctx, srcRemote, dstRemote, publishOptions)
	if err != nil {
		return fmt.Errorf("could not copy package: %w", err)
	}

	l.Debug("publisher2.PublishOCI done", "duration", time.Since(start))
	return nil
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

// PublishPackageToReference takes a package layout and pushes the package to the given registry.
// dst is the path to the registry namespace, e.g. my-registry.com/my-namespace. The full package ref is created using the package name and returned
func PublishPackageToReference(ctx context.Context, pkgLayout *layout.PackageLayout, dst ociref.Reference, opts PublishPackageOptions) (ociref.Reference, error) {
	l := logger.From(ctx)

	// disallow infinite or negative
	if opts.Retries <= 0 {
		if opts.Retries < 0 {
			return ociref.Reference{}, fmt.Errorf("retries cannot be negative")
		}
		l.Debug("retries set to default", "retries", defaultPublishRetries)
		opts.Retries = defaultPublishRetries
	}

	// Validate inputs
	l.Debug("validating PublishOpts")
	if err := dst.ValidateRegistry(); err != nil {
		return ociref.Reference{}, fmt.Errorf("invalid registry: %w", err)
	}
	if pkgLayout == nil {
		return ociref.Reference{}, fmt.Errorf("package layout must be specified")
	}

	internalv1alpha1.WarnIfDeprecated(ctx, pkgLayout.Definition())

	referenceOptions := zoci.ReferenceFromMetadataOptions{
		Tag: opts.Tag,
	}
	// Build Reference for remote from registry location and pkg
	pkgRef, err := zoci.PackageReferenceWithOptions(dst.String(), pkgLayout.Definition(), referenceOptions)
	if err != nil {
		return ociref.Reference{}, err
	}

	if err := pushToRemote(ctx, pkgLayout, pkgRef, opts.OCIConcurrency, opts.Retries, zoci.RemoteClientOptionsV2{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.RegistryTLS,
	}); err != nil {
		return ociref.Reference{}, err
	}

	return pkgRef, nil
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

// PublishSkeletonToReference takes a Path to the package definition and uploads a skeleton package to the given a registry.
// dst is the path to the registry namespace, e.g. my-registry.com/my-namespace. The full package ref is created using the package name and returned
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
func PublishSkeletonToReference(ctx context.Context, path string, ref ociref.Reference, opts PublishSkeletonOptions) (_ ociref.Reference, err error) {
	l := logger.From(ctx)

	// disallow infinite or negative
	if opts.Retries <= 0 {
		if opts.Retries < 0 {
			return ociref.Reference{}, fmt.Errorf("retries cannot be negative")
		}
		l.Debug("retries set to default", "retries", defaultPublishRetries)
		opts.Retries = defaultPublishRetries
	}

	cachePath, err := utils.ResolveCachePath(opts.CachePath)
	if err != nil {
		return ociref.Reference{}, err
	}
	opts.CachePath = cachePath

	// Validate inputs
	l.Debug("validating PublishOpts")
	if err := ref.ValidateRegistry(); err != nil {
		return ociref.Reference{}, fmt.Errorf("invalid registry: %w", err)
	}
	if path == "" {
		return ociref.Reference{}, fmt.Errorf("path must be specified")
	}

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
		return ociref.Reference{}, err
	}
	defer func() {
		err = errors.Join(err, loaded.Close())
	}()
	pkg := loaded.Definition
	internalv1alpha1.WarnAuthorIfDeprecated(ctx, pkg)
	for _, comp := range pkg.Components {
		if comp.ImageArchives != nil {
			return ociref.Reference{}, fmt.Errorf("cannot publish skeleton package with image archives")
		}
	}
	// Create skeleton buildpath
	createOpts := assemble.AssembleSkeletonOptions{
		Flavor:               opts.Flavor,
		WithBuildMachineInfo: opts.WithBuildMachineInfo,
	}
	pkgLayout, err := assemble.AssembleSkeleton(ctx, loaded, createOpts)
	if err != nil {
		return ociref.Reference{}, fmt.Errorf("unable to create skeleton: %w", err)
	}
	referenceOptions := zoci.ReferenceFromMetadataOptions{
		Tag: opts.Tag,
	}
	// Build Reference for remote from registry location and pkg
	pkgRef, err := zoci.PackageReferenceWithOptions(ref.String(), pkgLayout.Definition(), referenceOptions)
	if err != nil {
		return ociref.Reference{}, err
	}
	err = pushToRemote(ctx, pkgLayout, pkgRef, opts.OCIConcurrency, opts.Retries, zoci.RemoteClientOptionsV2{
		RemoteOptions: opts.RemoteOptions,
		RegistryTLS:   opts.DestinationRegistryTLS,
	})
	if err != nil {
		return ociref.Reference{}, err
	}
	return pkgRef, nil
}

// pushToRemote pushes a package to the given reference
func pushToRemote(ctx context.Context, layout *layout.PackageLayout, ref ociref.Reference, concurrency int, retries int, remoteOpts zoci.RemoteClientOptionsV2) error {
	arch := layout.Definition().Metadata.Architecture
	// Set platform
	platform := ociv2.PlatformForArch(arch)

	remote, err := zoci.NewRemoteV2(ctx, ref, platform, remoteOpts)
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
