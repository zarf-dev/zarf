// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/oci/cache"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
)

// ResolveRoot returns the root descriptor for the remote repository
func (o *OrasRemote) ResolveRoot(ctx context.Context) (ocispec.Descriptor, error) {
	// first try to resolve the reference into an OCI descriptor directly
	desc, err := o.repo.Resolve(ctx, o.repo.Reference.Reference)
	// if we succeeded and it's not an index, return it
	// otherwise we will use oras.Resolve which will fetch the index, then resolve the manifest
	// w/ the target platform
	//
	// this error is purposefully ignored, as we want to try oras.Resolve if the first attempt fails
	if err == nil && desc.MediaType != ocispec.MediaTypeImageIndex {
		return desc, nil
	}

	if o.targetPlatform == nil && desc.MediaType == ocispec.MediaTypeImageIndex {
		return ocispec.Descriptor{}, fmt.Errorf("%q resolved to an image index, but no target platform was specified", o.repo.Reference.Reference)
	}

	resolveOpts := oras.ResolveOptions{
		TargetPlatform: o.targetPlatform,
	}
	// if the first attempt failed to resolve, or returned an index, try again with oras.Resolve
	return oras.Resolve(ctx, o.repo, o.repo.Reference.Reference, resolveOpts)
}

// FetchRoot fetches the root manifest from the remote repository.
func (o *OrasRemote) FetchRoot(ctx context.Context) (*Manifest, error) {
	if o.root != nil {
		return o.root, nil
	}
	// get the manifest descriptor
	descriptor, err := o.ResolveRoot(ctx)
	if err != nil {
		return nil, err
	}

	// fetch the manifest
	root, err := o.FetchManifest(ctx, descriptor)
	if err != nil {
		return nil, err
	}
	o.root = root
	return o.root, nil
}

// FetchManifest fetches the manifest with the given descriptor from the remote repository.
func (o *OrasRemote) FetchManifest(ctx context.Context, desc ocispec.Descriptor) (manifest *Manifest, err error) {
	return FetchUnmarshal[*Manifest](ctx, o, json.Unmarshal, desc)
}

// src returns the read target for layer fetches, wrapping the repository with the
// layer cache when one is configured.
func (o *OrasRemote) src() oras.ReadOnlyTarget {
	var source oras.ReadOnlyTarget = o.repo
	if policy := o.retryPolicy; policy != nil {
		source = ocitransport.WithReadRetry(o.repo, func(attempt int, err error) (time.Duration, error) {
			return policy.Retry(attempt, nil, err)
		})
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
