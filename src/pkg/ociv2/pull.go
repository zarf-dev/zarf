// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
)

// CopyLayersOptions configures a layer copy.
type CopyLayersOptions struct {
	// Concurrency limits the number of concurrent copy tasks. Zero uses the default.
	Concurrency int
	// Progress reports bytes transferred and total selected bytes periodically.
	// A nil callback disables progress reporting.
	Progress Report
}

// CopyLayers copies the selected layers to target with optional progress reporting.
func (o *OrasRemote) CopyLayers(ctx context.Context, layers []ocispec.Descriptor, target oras.Target, opts CopyLayersOptions) error {
	copyOpts := o.GetDefaultCopyOpts()
	if opts.Concurrency != 0 {
		copyOpts.Concurrency = opts.Concurrency
	}
	if opts.Progress != nil {
		tracked := NewTrackedTarget(target, SumDescsSize(layers), opts.Progress)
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

	_, err := oras.Copy(ctx, o.src(), o.ref.GetReference(), target, o.ref.String(), copyOpts)
	return err
}
