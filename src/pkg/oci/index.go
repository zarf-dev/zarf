// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	registryremote "oras.land/oras-go/v2/registry/remote"
)

// PushUpdatedIndex uploads an OCI image index by digest and returns its descriptor.
// See [Repository.PushUpdatedIndex] for merge behavior and manifest requirements.
func (o *OrasRemote) PushUpdatedIndex(ctx context.Context, baseTag string, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	repository := Repository{transport: ocitransport.WrapRepository(o.repo)}
	return repository.PushUpdatedIndex(ctx, baseTag, manifest)
}

// UpdateIndexWithDescriptor updates the index referenced by tag for platform and
// pushes the resulting immutable descriptor without changing the tag.
//
// Deprecated: Set manifest.Platform and use [Repository.PushUpdatedIndex] or
// [OrasRemote.PushUpdatedIndex].
func UpdateIndexWithDescriptor(ctx context.Context, repo *registryremote.Repository, tag string, platform ocispec.Platform, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	return ocitransport.WrapRepository(repo).PushUpdatedIndex(ctx, tag, platform, manifest)
}
