// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package utils provides generic utility functions.
package utils

import (
	"context"

	"github.com/zarf-dev/zarf/src/internal/cosignartifacts"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2/registry/remote/auth"
)

// GetCosignArtifacts returns signatures and attestations for the given image.
//
// Deprecated: Use the batch lookup in [github.com/zarf-dev/zarf/src/pkg/images.GetCosignArtifacts].
func GetCosignArtifacts(ctx context.Context, image string, client *auth.Client, remoteOptions types.RemoteOptions) ([]string, error) {
	return cosignartifacts.Lookup(ctx, image, client, remoteOptions)
}
