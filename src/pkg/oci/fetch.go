// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/oci/cache"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
)

// Fetcher reads OCI content by descriptor.
type Fetcher interface {
	Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error)
}

// Resolve returns the manifest or index descriptor at reference without selecting
// a platform. A missing reference returns an error matching the v2 ErrNotFound.
func (o *OrasRemote) Resolve(ctx context.Context, reference string) (ocispec.Descriptor, error) {
	return ocitransport.WrapRepository(o.repo).ResolveDescriptor(ctx, reference)
}

// ResolveRoot returns the root descriptor for the remote repository.
// If an artifact exists without a matching platform, the error matches the v2 ErrPlatformNotFound.
func (o *OrasRemote) ResolveRoot(ctx context.Context) (ocispec.Descriptor, error) {
	return ocitransport.WrapRepository(o.repo).Resolve(ctx, o.repo.Reference.Reference, o.targetPlatform)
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
	return FetchAndUnmarshal[*Manifest](ctx, o, json.Unmarshal, desc)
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

// Fetch reads the content for the given descriptor using the configured layer
// cache and retry policy.
// Missing content errors match the v2 ErrNotFound.
func (o *OrasRemote) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	reader, err := o.src().Fetch(ctx, desc)
	return reader, ocitransport.ClassifyError(err)
}

// Exists checks whether the content identified by desc is present in the registry.
func (o *OrasRemote) Exists(ctx context.Context, desc ocispec.Descriptor) (bool, error) {
	return o.repo.Exists(ctx, desc)
}

// Predecessors returns descriptors for manifests that directly reference desc in the registry.
func (o *OrasRemote) Predecessors(ctx context.Context, desc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	return o.repo.Predecessors(ctx, desc)
}

// Referrers calls fn for each page of manifests in the registry that directly
// reference desc. An empty artifactType matches all artifact types.
func (o *OrasRemote) Referrers(ctx context.Context, desc ocispec.Descriptor, artifactType string, fn func([]ocispec.Descriptor) error) error {
	return o.repo.Referrers(ctx, desc, artifactType, fn)
}

// FetchLayer fetches (and digest-verifies) the layer with the given descriptor.
func (o *OrasRemote) FetchLayer(ctx context.Context, desc ocispec.Descriptor) (bytes []byte, err error) {
	return content.FetchAll(ctx, o, desc)
}

// FetchLayerReader fetches the layer with the given descriptor from the remote repository.
//
// Deprecated: The returned reader hides the underlying stream's Close method.
// Use [OrasRemote.FetchLayer] to read and verify the entire layer.
func (o *OrasRemote) FetchLayerReader(ctx context.Context, desc ocispec.Descriptor) (*content.VerifyReader, error) {
	r, err := o.Fetch(ctx, desc)
	if err != nil {
		return nil, err
	}
	return content.NewVerifyReader(r, desc), nil
}

// FetchJSONFile fetches and unmarshals the JSON file at path, located via the manifest.
//
// Deprecated: Use [FetchJSON].
func FetchJSONFile[T any](ctx context.Context, fetcher content.Fetcher, manifest *Manifest, path string) (T, error) {
	return FetchJSON[T](ctx, fetcher, manifest, path)
}

// FetchJSON fetches, verifies, and unmarshals the JSON file at path in the manifest.
func FetchJSON[T any](ctx context.Context, fetcher Fetcher, manifest *Manifest, path string) (result T, err error) {
	descriptor := manifest.Locate(path)
	if IsEmptyDescriptor(descriptor) {
		return result, fmt.Errorf("unable to find %s in the manifest", path)
	}
	return FetchAndUnmarshal[T](ctx, fetcher, json.Unmarshal, descriptor)
}

// FetchUnmarshal fetches, verifies, and unmarshals the content for descriptor.
//
// Deprecated: Use [FetchAndUnmarshal].
func FetchUnmarshal[T any](ctx context.Context, fetcher content.Fetcher, unmarshaler func(data []byte, v any) error, descriptor ocispec.Descriptor) (T, error) {
	return FetchAndUnmarshal[T](ctx, fetcher, unmarshaler, descriptor)
}

// FetchAndUnmarshal fetches and verifies the content for descriptor before unmarshaling it.
func FetchAndUnmarshal[T any](ctx context.Context, fetcher Fetcher, unmarshaler func(data []byte, v any) error, descriptor ocispec.Descriptor) (result T, err error) {
	b, err := content.FetchAll(ctx, fetcher, descriptor)
	if err != nil {
		return result, err
	}
	if err := unmarshaler(b, &result); err != nil {
		return result, err
	}
	return result, nil
}
