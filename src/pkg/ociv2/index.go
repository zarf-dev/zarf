// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/errdef"
)

// StageIndex merges manifest into the index currently referenced by tag,
// replacing any manifest for the remote's target architecture. It writes the
// new index by digest and returns a descriptor with inline index content.
// Pass that descriptor to [OrasRemote.Tag] to publish the index under a tag.
func (o *OrasRemote) StageIndex(ctx context.Context, tag string, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	index, err := o.fetchIndex(ctx, tag)
	if err != nil {
		if !errors.Is(err, errdef.ErrNotFound) {
			return ocispec.Descriptor{}, err
		}
		index = ocispec.Index{
			MediaType: ocispec.MediaTypeImageIndex,
			Versioned: specs.Versioned{SchemaVersion: 2},
		}
	}

	platform := *o.targetPlatform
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
	if err := o.repo.Push(ctx, indexDescriptor, bytes.NewReader(indexBytes)); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("push OCI index: %w", err)
	}

	// Tag can reuse the exact staged bytes when the registry has yet to make
	// the digest available for reads.
	indexDescriptor.Data = indexBytes
	return indexDescriptor, nil
}

func (o *OrasRemote) fetchIndex(ctx context.Context, tag string) (index ocispec.Index, err error) {
	descriptor, reader, err := o.repo.FetchReference(ctx, tag)
	if err != nil {
		return ocispec.Index{}, err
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
