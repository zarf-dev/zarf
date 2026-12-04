// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
)

// CopyLayers copies the selected layers using caller-supplied ORAS options.
// A nil progress callback disables progress reporting.
func (o *OrasRemote) CopyLayers(ctx context.Context, layers []ocispec.Descriptor, target oras.Target, copyOpts oras.CopyOptions, progress Report) error {
	if progress != nil {
		tracked := NewTrackedTarget(target, SumDescsSize(layers), progress)
		tracked.StartReporting(ctx)
		defer tracked.StopReporting()
		target = tracked.CopyTarget()
	}
	return o.CopyToTarget(ctx, layers, target, copyOpts)
}

// CopyToTarget copies the selected layers using caller-supplied ORAS options.
func (o *OrasRemote) CopyToTarget(ctx context.Context, layers []ocispec.Descriptor, target oras.Target, copyOpts oras.CopyOptions) error {
	layerDigests := make(map[string]struct{}, len(layers))
	for _, layer := range layers {
		if len(layer.Digest.String()) > 0 {
			layerDigests[layer.Digest.Encoded()] = struct{}{}
		}
	}
	preCopy := copyOpts.PreCopy
	copyOpts.PreCopy = func(ctx context.Context, desc ocispec.Descriptor) error {
		if preCopy != nil {
			if err := preCopy(ctx, desc); err != nil {
				return err
			}
		}

		if _, found := layerDigests[desc.Digest.Encoded()]; found {
			return nil
		}

		return oras.SkipNode
	}
	if mountFrom := copyOpts.MountFrom; mountFrom != nil {
		copyOpts.MountFrom = func(ctx context.Context, desc ocispec.Descriptor) ([]string, error) {
			// ORAS can mount a blob without calling PreCopy.
			if _, found := layerDigests[desc.Digest.Encoded()]; !found {
				return nil, nil
			}
			return mountFrom(ctx, desc)
		}
	}

	_, err := oras.Copy(ctx, o.src(), o.ref.GetReference(), target, o.ref.String(), copyOpts)
	return err
}
