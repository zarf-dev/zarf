// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"
	"errors"
	"fmt"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/errdef"
	"golang.org/x/sync/errgroup"
)

// CopyLayers copies selected layers from the specified root by digest. Use
// the manifest's layer descriptors, including their titles. Each requested
// layer is present in the target on success. The copy options apply to each
// layer as a single object. If concurrency is non-positive, CopyLayers uses
// [DefaultConcurrency]. Use [oras.Copy] with explicit references to copy and tag
// an artifact graph. A nil report disables progress.
func (o *OrasRemote) CopyLayers(ctx context.Context, root ocispec.Descriptor, layers []ocispec.Descriptor, target oras.Target, opts oras.CopyGraphOptions, report Report) error {
	o.rootMu.Lock()
	snapshot := o.root
	o.rootMu.Unlock()
	var manifest *Manifest
	if snapshot != nil && content.Equal(root, snapshot.descriptor) {
		manifest = snapshot.manifest
	} else {
		var err error
		manifest, err = o.FetchManifest(ctx, root)
		if err != nil {
			return err
		}
	}

	selected, err := selectLayers(root, manifest, layers)
	if err != nil {
		return err
	}
	if target == nil {
		return errors.New("nil layer copy target")
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = DefaultConcurrency
	}
	// Each layer is an independent copy root so a manifest already in the
	// destination cannot suppress a copy, and layer content stays opaque.
	opts.FindSuccessors = func(context.Context, content.Fetcher, ocispec.Descriptor) ([]ocispec.Descriptor, error) {
		return nil, nil
	}
	if preCopy := opts.PreCopy; preCopy != nil {
		opts.PreCopy = func(ctx context.Context, desc ocispec.Descriptor) error {
			err := preCopy(ctx, desc)
			if !errors.Is(err, oras.SkipNode) {
				return err
			}
			exists, err := target.Exists(ctx, desc)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("cannot skip layer %s: missing from target: %w", desc.Digest, errdef.ErrNotFound)
			}
			return oras.SkipNode
		}
	}

	source := o.src()
	return WithCopyProgress(ctx, target, SumDescsSize(selected), report, func(dst oras.Target) error {
		group, copyCtx := errgroup.WithContext(ctx)
		group.SetLimit(opts.Concurrency)
		for _, layer := range selected {
			group.Go(func() error {
				if err := copyCtx.Err(); err != nil {
					return err
				}
				return oras.CopyGraph(copyCtx, source, dst, layer, opts)
			})
		}
		return group.Wait()
	})
}

// A title distinguishes files that share blob content in a package manifest.
type layerKey struct {
	digest    digest.Digest
	size      int64
	mediaType string
	title     string
}

func keyForLayer(desc ocispec.Descriptor) layerKey {
	return layerKey{desc.Digest, desc.Size, desc.MediaType, desc.Annotations[ocispec.AnnotationTitle]}
}

func selectLayers(root ocispec.Descriptor, manifest *Manifest, layers []ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	available := make(map[layerKey]int, len(manifest.Layers))
	for i, layer := range manifest.Layers {
		available[keyForLayer(layer)] = i
	}

	selected := make([]ocispec.Descriptor, 0, len(layers))
	seen := make([]bool, len(manifest.Layers))
	for _, layer := range layers {
		key := keyForLayer(layer)
		if err := validateDescriptor(layer); err != nil {
			return nil, fmt.Errorf("invalid layer %q for manifest %s: %w", key.title, root.Digest, err)
		}
		index, found := available[key]
		if !found {
			return nil, fmt.Errorf("layer %s (%q) is missing from manifest %s: %w", key.digest, key.title, root.Digest, errdef.ErrNotFound)
		}
		if seen[index] {
			continue
		}
		selected = append(selected, cloneDescriptor(manifest.Layers[index]))
		seen[index] = true
	}
	return selected, nil
}
