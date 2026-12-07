// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"

	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"oras.land/oras-go/v2/registry"
)

// PublishFromOCI copies a package between OCI registries.
//
// Deprecated: Use [PublishFromReference] with ociref.Reference.
func PublishFromOCI(ctx context.Context, src, dst registry.Reference, opts PublishFromOCIOptions) error {
	return ocicompat.WithLegacyErrors(PublishFromReference(ctx, ocicompat.FromLegacy(src), ocicompat.FromLegacy(dst), opts))
}

// PublishPackage publishes a package to a registry namespace.
//
// Deprecated: Use [PublishPackageToReference] with ociref.Namespace.
func PublishPackage(ctx context.Context, pkgLayout *layout.PackageLayout, dst registry.Reference, opts PublishPackageOptions) (registry.Reference, error) {
	destination, err := ocicompat.NamespaceFromLegacy(dst)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(err)
	}
	ref, err := PublishPackageToReference(ctx, pkgLayout, destination, opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}

// PublishSkeleton publishes a v1alpha1 skeleton to a registry namespace.
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
// Use [PublishSkeletonTo] to publish to an ociref.Namespace.
func PublishSkeleton(ctx context.Context, path string, ref registry.Reference, opts PublishSkeletonOptions) (registry.Reference, error) {
	destination, err := ocicompat.NamespaceFromLegacy(ref)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(err)
	}
	published, err := PublishSkeletonTo(ctx, path, destination, opts)
	return ocicompat.ToLegacy(published), ocicompat.WithLegacyErrors(err)
}
