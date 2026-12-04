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
// Deprecated: As of Zarf v1.2.0, use [PublishFromReference] with ociref.Reference.
// This function is eligible for removal starting in Zarf v1.6.0.
func PublishFromOCI(ctx context.Context, src, dst registry.Reference, opts PublishFromOCIOptions) error {
	return ocicompat.WithLegacyErrors(PublishFromReference(ctx, ocicompat.FromLegacy(src), ocicompat.FromLegacy(dst), opts))
}

// PublishPackage publishes a package to a registry namespace.
//
// Deprecated: As of Zarf v1.2.0, use [PublishPackageToReference] with ociref.Reference.
// This function is eligible for removal starting in Zarf v1.6.0.
func PublishPackage(ctx context.Context, pkgLayout *layout.PackageLayout, dst registry.Reference, opts PublishPackageOptions) (registry.Reference, error) {
	ref, err := PublishPackageToReference(ctx, pkgLayout, ocicompat.FromLegacy(dst), opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}

// PublishSkeleton publishes a v1alpha1 skeleton to a registry namespace.
//
// Deprecated: As of Zarf v1.2.0, use [PublishSkeletonToReference] with ociref.Reference.
// This function is eligible for removal starting in Zarf v1.6.0.
func PublishSkeleton(ctx context.Context, path string, ref registry.Reference, opts PublishSkeletonOptions) (registry.Reference, error) {
	published, err := PublishSkeletonToReference(ctx, path, ocicompat.FromLegacy(ref), opts)
	return ocicompat.ToLegacy(published), ocicompat.WithLegacyErrors(err)
}
