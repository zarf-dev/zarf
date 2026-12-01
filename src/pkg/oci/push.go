// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
)

// UpdateIndex updates the index for the given package and changes the remote's
// active selector to tag.
func (o *OrasRemote) UpdateIndex(ctx context.Context, tag string, publishedDesc ocispec.Descriptor) error {
	o.repo.Reference.Reference = tag
	o.root = nil
	return ocipackage.UpdateIndex(ctx, ocitransport.WrapRepository(o.repo), tag, o.targetPlatform, publishedDesc)
}
