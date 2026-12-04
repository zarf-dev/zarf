// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"

	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"oras.land/oras-go/v2/registry"
)

// PublishFromOCI copies a package between full registry references.
//
// Deprecated: Use [CopyPackage] with [oci.Reference].
func PublishFromOCI(ctx context.Context, src, dst registry.Reference, opts PublishFromOCIOptions) error {
	if dst.Reference == "" {
		dst.Reference = src.Reference
	}
	return CopyPackage(ctx, referenceFromORAS(src), referenceFromORAS(dst), opts)
}

// PublishPackage publishes a package to a registry or namespace and returns
// the full registry reference.
//
// Deprecated: Use [PublishPackageTo] with [oci.Reference].
func PublishPackage(ctx context.Context, pkgLayout *layout.PackageLayout, dst registry.Reference, opts PublishPackageOptions) (registry.Reference, error) {
	ref, err := PublishPackageTo(ctx, pkgLayout, referenceFromORAS(dst), opts)
	return referenceToORAS(ref), err
}

// PublishSkeleton publishes a skeleton package to a registry or namespace and
// returns the full registry reference.
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
// FIXME: probably need alternative function here as well
func PublishSkeleton(ctx context.Context, path string, dst registry.Reference, opts PublishSkeletonOptions) (registry.Reference, error) {
	ref, err := publishSkeleton(ctx, path, referenceFromORAS(dst), opts)
	return referenceToORAS(ref), err
}

func referenceFromORAS(ref registry.Reference) oci.Reference {
	tag, digest := ocitransport.SplitLegacySelector(ref.Reference)
	return oci.Reference{Registry: ref.Registry, Repository: ref.Repository, Tag: tag, Digest: digest}
}

func referenceToORAS(ref oci.Reference) registry.Reference {
	return registry.Reference{Registry: ref.Registry, Repository: ref.Repository, Reference: ref.Selector()}
}
