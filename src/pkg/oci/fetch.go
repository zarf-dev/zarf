// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/oci/cache"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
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

// FetchBlobAt opens the blob identified by desc at a zero-based byte offset.
// An offset less than zero or greater than desc.Size is invalid. An offset equal
// to desc.Size returns an empty reader. A  nonzero offset requires the
// registry to support byte range requests for blobs.
//
// The caller must close the returned reader. This method uses the remote's
// credentials and transport, but not its layer cache.
func (o *OrasRemote) FetchBlobAt(ctx context.Context, desc ocispec.Descriptor, offset int64) (io.ReadCloser, error) {
	if err := desc.Digest.Validate(); err != nil {
		return nil, fmt.Errorf("invalid blob digest: %w", err)
	}
	if offset < 0 || offset > desc.Size {
		return nil, fmt.Errorf("blob offset %d outside descriptor size %d", offset, desc.Size)
	}
	if offset == desc.Size {
		return http.NoBody, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	body, err := openBlobAt(ctx, o.repo, desc, offset)
	if err != nil {
		cancel()
		return nil, err
	}
	return &retryReader{ctx: ctx, cancel: cancel, source: o.repo, desc: desc, policy: o.retryPolicy, body: body, offset: offset}, nil
}

// TODO(https://github.com/oras-project/oras-go/issues/1794): Replace openBlobAt
// with ORAS's direct ranged fetch once available in Zarf's ORAS dependency.
// Use the ORAS primitive for initial offset reads and read retries.
func openBlobAt(ctx context.Context, repo *remote.Repository, desc ocispec.Descriptor, offset int64) (io.ReadCloser, error) {
	if offset == 0 {
		return repo.Blobs().Fetch(ctx, desc)
	}

	ref := repo.Reference
	scheme := "https"
	if repo.PlainHTTP {
		scheme = "http"
	}
	blobURL := url.URL{
		Scheme: scheme,
		Host:   ref.Registry,
		Path:   "/v2/" + ref.Repository + "/blobs/" + desc.Digest.String(),
	}
	ctx = auth.AppendRepositoryScope(ctx, ref, auth.ActionPull)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, blobURL.String(), nil)
	if err != nil {
		return nil, err
	}
	lastByte := desc.Size - 1
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, lastByte))
	// Offsets count bytes in the blob itself, not in an HTTP-compressed response.
	req.Header.Set("Accept-Encoding", "identity")

	client := repo.Client
	if client == nil {
		client = auth.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if err := validateBlobRangeResponse(resp, offset, desc.Size); err != nil {
		return nil, fmt.Errorf("fetch blob %s at offset %d: %w", desc.Digest, offset, errors.Join(err, resp.Body.Close()))
	}
	return resp.Body, nil
}

func validateBlobRangeResponse(resp *http.Response, offset, size int64) error {
	switch resp.StatusCode {
	case http.StatusNotFound:
		return errdef.ErrNotFound
	case http.StatusPartialContent:
	default:
		return fmt.Errorf("expected partial content, got HTTP %d", resp.StatusCode)
	}

	wantRange := fmt.Sprintf("bytes %d-%d/%d", offset, size-1, size)
	if resp.Header.Get("Content-Range") != wantRange {
		return fmt.Errorf("unexpected Content-Range, want %q", wantRange)
	}
	if encoding := resp.Header.Get("Content-Encoding"); resp.Uncompressed || (encoding != "" && encoding != "identity") {
		return fmt.Errorf("expected an unencoded blob response")
	}
	if remaining := size - offset; resp.ContentLength >= 0 && resp.ContentLength != remaining {
		return fmt.Errorf("Content-Length is %d, want %d", resp.ContentLength, remaining)
	}
	return nil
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
