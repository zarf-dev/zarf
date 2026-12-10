// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"errors"
	"fmt"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
	"golang.org/x/sync/errgroup"
)

// CopyLayers validates all selected layers against root and copies one layer
// per digest. It returns the descriptors used for the copy, preferring titled
// layers so callers can restore other filenames from the materialized files.
// Copy options apply to each blob. Non-positive concurrency uses [DefaultConcurrency],
// and a nil report disables progress. Use [oras.Copy] to copy and tag an artifact graph.
func (o *Remote) CopyLayers(ctx context.Context, root ocispec.Descriptor, layers []ocispec.Descriptor, target oras.Target, opts oras.CopyGraphOptions, report Report) ([]ocispec.Descriptor, error) {
	blobs, err := o.selectLayerBlobs(ctx, root, layers)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, errors.New("nil layer copy target")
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
	err = WithCopyProgress(ctx, target, spec.SumDescsSize(blobs), report, func(dst oras.Target) error {
		group, copyCtx := errgroup.WithContext(ctx)
		group.SetLimit(opts.Concurrency)
		for _, layer := range blobs {
			group.Go(func() error {
				if err := copyCtx.Err(); err != nil {
					return err
				}
				return oras.CopyGraph(copyCtx, source, dst, layer, opts)
			})
		}
		return group.Wait()
	})
	if err != nil {
		return nil, err
	}
	return blobs, nil
}

func (o *Remote) selectLayerBlobs(ctx context.Context, root ocispec.Descriptor, layers []ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	o.rootMu.Lock()
	snapshot := o.root
	o.rootMu.Unlock()
	if snapshot != nil && content.Equal(root, snapshot.descriptor) {
		return selectLayerBlobs(root, snapshot.manifest, layers)
	}
	manifest, err := o.FetchManifest(ctx, root)
	if err != nil {
		return nil, err
	}
	return selectLayerBlobs(root, manifest, layers)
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

func selectLayerBlobs(root ocispec.Descriptor, manifest *ocispec.Manifest, layers []ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	available := make(map[layerKey]int, len(manifest.Layers))
	for i, layer := range manifest.Layers {
		available[keyForLayer(layer)] = i
	}

	blobs := make([]ocispec.Descriptor, 0, len(layers))
	byDigest := make(map[digest.Digest]int, len(layers))
	for _, layer := range layers {
		key := keyForLayer(layer)
		if err := spec.ValidateDescriptor(layer); err != nil {
			return nil, fmt.Errorf("invalid layer %q for manifest %s: %w", key.title, root.Digest, err)
		}
		manifestIndex, found := available[key]
		if !found {
			return nil, fmt.Errorf("layer %s (%q) is missing from manifest %s: %w", key.digest, key.title, root.Digest, errdef.ErrNotFound)
		}
		blobIndex, found := byDigest[key.digest]
		if !found {
			byDigest[key.digest] = len(blobs)
			blobs = append(blobs, spec.CloneDescriptor(manifest.Layers[manifestIndex]))
			continue
		}
		prior := blobs[blobIndex]
		if prior.Size != key.size {
			return nil, fmt.Errorf("layers with digest %s have different sizes: %d and %d", key.digest, prior.Size, key.size)
		}
		if prior.Annotations[ocispec.AnnotationTitle] == "" && key.title != "" {
			blobs[blobIndex] = spec.CloneDescriptor(manifest.Layers[manifestIndex])
		}
	}
	return blobs, nil
}
