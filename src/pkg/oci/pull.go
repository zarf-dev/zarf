// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"oras.land/oras-go/v2"
)

// CopyToTarget copies the given layers from the remote repository to the given target.
//
// Deprecated: Use the package pull API to copy package layers to disk.
func (o *OrasRemote) CopyToTarget(ctx context.Context, layers []ocispec.Descriptor, target oras.Target, copyOpts oras.CopyOptions) error {
	return ocitransport.CopySelectedLayers(ctx, o.src(), o.repo.Reference.String(), target, layers, copyOpts)
}
