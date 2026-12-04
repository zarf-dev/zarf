// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package utils

import (
	"context"
	"fmt"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
)

// GetCosignArtifacts returns signatures and attestations for the given image.
//
// Deprecated: As of Zarf v1.2.0, use [GetCosignArtifactsV3] with an ORAS v3 auth client.
// This function is eligible for removal starting in Zarf v1.6.0.
func GetCosignArtifacts(ctx context.Context, image string, client *auth.Client, remoteOptions types.RemoteOptions) ([]string, error) {
	if client == nil {
		return nil, fmt.Errorf("auth client is required")
	}
	return getCosignArtifacts(ctx, image, remoteOptions, errdef.ErrNotFound, func(ctx context.Context, reference string, plainHTTP bool) (ocispec.Descriptor, error) {
		repo, err := remote.NewRepository(reference)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		repo.PlainHTTP = plainHTTP
		repo.Client = client
		return repo.Resolve(ctx, reference)
	})
}
