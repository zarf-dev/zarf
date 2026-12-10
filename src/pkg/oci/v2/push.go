// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"bytes"
	"context"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// Tag publishes an existing manifest or index under tag in the remote's
// repository. It uses inline content when present and fetches by digest
// otherwise.
func (o *OrasRemote) Tag(ctx context.Context, desc ocispec.Descriptor, tag string) error {
	ref, err := o.repo.ParseReference(tag)
	if err != nil {
		return err
	}
	if desc.Data != nil {
		err = o.repo.Manifests().PushReference(ctx, desc, bytes.NewReader(desc.Data), ref.GetReference())
	} else {
		err = o.repo.Tag(ctx, desc, ref.GetReference())
	}
	if err != nil {
		return err
	}
	if o.ref.Digest() == "" && ref.Digest == "" && ref.Tag == o.ref.Tag() {
		o.rootMu.Lock()
		o.root = nil
		o.rootMu.Unlock()
	}
	return nil
}
