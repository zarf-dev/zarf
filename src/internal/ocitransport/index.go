// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
)

// PushUpdatedIndex replaces or adds the manifest for platform in the index at
// tag, then uploads the new index by digest. The tag keeps its current value.
func (r *Repository) PushUpdatedIndex(ctx context.Context, tag string, platform ocispec.Platform, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	index, err := r.fetchIndex(ctx, tag)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return ocispec.Descriptor{}, err
		}
		index = ocispec.Index{
			MediaType: ocispec.MediaTypeImageIndex,
			Versioned: specs.Versioned{SchemaVersion: 2},
		}
	}

	manifest.Platform = &platform
	updated := false
	for i, existing := range index.Manifests {
		if existing.Platform != nil && existing.Platform.Architecture == platform.Architecture {
			index.Manifests[i] = manifest
			updated = true
			break
		}
	}
	if !updated {
		index.Manifests = append(index.Manifests, manifest)
	}

	indexBytes, err := json.Marshal(index)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("marshal OCI index: %w", err)
	}
	indexDescriptor := content.NewDescriptorFromBytes(ocispec.MediaTypeImageIndex, indexBytes)
	if err := r.repo.Push(ctx, indexDescriptor, bytes.NewReader(indexBytes)); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("push OCI index: %w", ClassifyError(err))
	}
	return indexDescriptor, nil
}

func (r *Repository) fetchIndex(ctx context.Context, tag string) (index ocispec.Index, err error) {
	descriptor, reader, err := r.repo.FetchReference(ctx, tag)
	if err != nil {
		return ocispec.Index{}, ClassifyError(err)
	}
	defer func() {
		if closeErr := reader.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close OCI index: %w", closeErr)
		}
	}()

	if descriptor.MediaType != ocispec.MediaTypeImageIndex {
		return ocispec.Index{}, fmt.Errorf("OCI reference %q is %s, not an image index", tag, descriptor.MediaType)
	}

	indexBytes, err := content.ReadAll(reader, descriptor)
	if err != nil {
		return ocispec.Index{}, fmt.Errorf("read OCI index: %w", err)
	}
	if err := json.Unmarshal(indexBytes, &index); err != nil {
		return ocispec.Index{}, fmt.Errorf("unmarshal OCI index: %w", err)
	}
	return index, nil
}
