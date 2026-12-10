// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"
	"fmt"

	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"oras.land/oras-go/v2/registry"
)

// PublishFromOCI copies a package between OCI registries.
//
// Deprecated: Use [CopyPackageToRegistry] with ref.Reference.
//
// TODO: remove after v1.5.0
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

// PublishPackage publishes a package to a registry namespace.
//
// Deprecated: Use [PublishPackageToRegistry] with ref.Namespace.
//
// TODO: remove after v1.5.0
func PublishPackage(ctx context.Context, pkgLayout *layout.PackageLayout, dst registry.Reference, opts PublishPackageOptions) (registry.Reference, error) {
	destination, err := ocicompat.NamespaceFromLegacy(dst)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(err)
	}
	ref, err := PublishPackageToRegistry(ctx, pkgLayout, destination, opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}

// PublishSkeleton publishes a v1alpha1 skeleton to a registry namespace.
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
// Use [PublishSkeletonToRegistry] to publish to a ref.Namespace.
//
// TODO: remove after v1.5.0
func PublishSkeleton(ctx context.Context, path string, ref registry.Reference, opts PublishSkeletonOptions) (registry.Reference, error) {
	destination, err := ocicompat.NamespaceFromLegacy(ref)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(err)
	}
	published, err := PublishSkeletonToRegistry(ctx, path, destination, opts)
	return ocicompat.ToLegacy(published), ocicompat.WithLegacyErrors(err)
}
