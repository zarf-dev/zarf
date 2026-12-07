// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/zarf-dev/zarf/src/pkg/ociv2/cache"
)

type rootSnapshot struct {
	descriptor ocispec.Descriptor
	manifest   *Manifest
}

// ResolveRoot returns the root descriptor for the remote repository
func (o *OrasRemote) ResolveRoot(ctx context.Context) (ocispec.Descriptor, error) {
	reference := o.ref.GetReference()
	desc, err := o.repo.Resolve(ctx, reference)
	if err == nil {
		if desc.MediaType != ocispec.MediaTypeImageIndex {
			return desc, nil
		}
		if o.targetPlatform == nil {
			return ocispec.Descriptor{}, fmt.Errorf("%q resolved to an image index, but no target platform was specified", reference)
		}
		// Keep platform selection on the index that was resolved, even if the tag moves.
		reference = desc.Digest.String()
	}

	return oras.Resolve(ctx, o.repo, reference, oras.ResolveOptions{TargetPlatform: o.targetPlatform})
}

// FetchRoot returns a copy of the remote's root manifest.
func (o *OrasRemote) FetchRoot(ctx context.Context) (*Manifest, error) {
	root, err := o.fetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return root.manifest.clone(), nil
}

// FetchRootSnapshot returns the resolved root descriptor and its manifest.
// Both are caller-owned copies. Pass the descriptor to [OrasRemote.CopyLayers]
// to copy layers from this revision even if the tag has moved.
func (o *OrasRemote) FetchRootSnapshot(ctx context.Context) (ocispec.Descriptor, *Manifest, error) {
	root, err := o.fetchRoot(ctx)
	if err != nil {
		return ocispec.Descriptor{}, nil, err
	}
	return cloneDescriptor(root.descriptor), root.manifest.clone(), nil
}

func (o *OrasRemote) fetchRoot(ctx context.Context) (*rootSnapshot, error) {
	o.rootMu.Lock()
	defer o.rootMu.Unlock()

	if o.root != nil {
		return o.root, nil
	}
	descriptor, err := o.ResolveRoot(ctx)
	if err != nil {
		return nil, err
	}

	manifest, err := o.FetchManifest(ctx, descriptor)
	if err != nil {
		return nil, err
	}
	o.root = &rootSnapshot{descriptor: descriptor, manifest: manifest}
	return o.root, nil
}

// FetchManifest fetches and validates the manifest identified by desc.
func (o *OrasRemote) FetchManifest(ctx context.Context, desc ocispec.Descriptor) (*Manifest, error) {
	if err := validateDescriptor(desc); err != nil {
		return nil, fmt.Errorf("invalid manifest descriptor: %w", err)
	}
	manifest, err := FetchUnmarshal[*Manifest](ctx, o, json.Unmarshal, desc)
	if err != nil {
		return nil, fmt.Errorf("reading manifest %s: %w", desc.Digest, err)
	}
	if err := manifest.validate(); err != nil {
		return nil, fmt.Errorf("invalid manifest %s: %w", desc.Digest, err)
	}
	return manifest, nil
}

// src returns the read target for layer fetches, wrapping the repository with the
// layer cache when one is configured.
func (o *OrasRemote) src() oras.ReadOnlyTarget {
	var source oras.ReadOnlyTarget = o.repo
	if o.retryPolicy != nil {
		source = &retrySource{Repository: o.repo, policy: o.retryPolicy}
	}
	if o.cache != nil {
		return cache.New(source, o.cache)
	}
	return source
}

// Fetch fetches the content for the given descriptor, honoring the layer cache
// when configured. This satisfies oras content.Fetcher, so an OrasRemote can be
// passed directly to oras helpers such as content.FetchAll and FetchJSONFile.
func (o *OrasRemote) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	return o.src().Fetch(ctx, desc)
}

// FetchLayer fetches (and digest-verifies) the layer with the given descriptor.
func (o *OrasRemote) FetchLayer(ctx context.Context, desc ocispec.Descriptor) (bytes []byte, err error) {
	return content.FetchAll(ctx, o, desc)
}

// FetchLayerReader fetches the layer with the given descriptor from the remote repository.
func (o *OrasRemote) FetchLayerReader(ctx context.Context, desc ocispec.Descriptor) (*content.VerifyReader, error) {
	r, err := o.Fetch(ctx, desc)
	if err != nil {
		return nil, err
	}
	return content.NewVerifyReader(r, desc), nil
}

// FetchJSONFile fetches and unmarshals the JSON file at path, located via the manifest.
func FetchJSONFile[T any](ctx context.Context, fetcher content.Fetcher, manifest *Manifest, path string) (result T, err error) {
	descriptor := manifest.Locate(path)
	if IsEmptyDescriptor(descriptor) {
		return result, fmt.Errorf("unable to find %s in the manifest", path)
	}
	if err := validateDescriptor(descriptor); err != nil {
		return result, fmt.Errorf("invalid descriptor for %q: %w", path, err)
	}
	return FetchUnmarshal[T](ctx, fetcher, json.Unmarshal, descriptor)
}

// FetchUnmarshal fetches (and digest-verifies, via content.FetchAll) the descriptor and unmarshals it.
func FetchUnmarshal[T any](ctx context.Context, fetcher content.Fetcher, unmarshaler func(data []byte, v any) error, descriptor ocispec.Descriptor) (result T, err error) {
	b, err := content.FetchAll(ctx, fetcher, descriptor)
	if err != nil {
		return result, err
	}
	if err := unmarshaler(b, &result); err != nil {
		return result, err
	}
	return result, nil
}
