// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"errors"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	registryremote "oras.land/oras-go/v2/registry/remote"
)

// PushUpdatedIndex uploads an OCI image index by digest and returns its descriptor.
// It uses baseTag to read the existing index and starts a new one if the tag is
// missing. It returns an error if the tag points to another media type or the
// index fails verification.
// It replaces the first entry with the same architecture as manifest.Platform,
// or appends manifest if there is no match. The manifest must already exist in
// this repository and have a platform with a nonempty architecture.
//
// Use [OrasRemote.Tag] when the new index is ready to publish under a tag.
func (o *OrasRemote) PushUpdatedIndex(ctx context.Context, baseTag string, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	if err := ocitransport.ValidateTag(baseTag); err != nil {
		return ocispec.Descriptor{}, err
	}
	if manifest.Platform == nil || manifest.Platform.Architecture == "" {
		return ocispec.Descriptor{}, errors.New("manifest platform architecture is required")
	}
	return ocitransport.WrapRepository(o.repo).PushUpdatedIndex(ctx, baseTag, *manifest.Platform, manifest)
}

// UpdateIndexWithDescriptor updates the index referenced by tag for platform and
// pushes the resulting immutable descriptor without changing the tag.
//
// Deprecated: Set manifest.Platform and use [OrasRemote.PushUpdatedIndex], or use
// the package or component publishing APIs.
func UpdateIndexWithDescriptor(ctx context.Context, repo *registryremote.Repository, tag string, platform ocispec.Platform, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	return ocitransport.WrapRepository(repo).PushUpdatedIndex(ctx, tag, platform, manifest)
}
