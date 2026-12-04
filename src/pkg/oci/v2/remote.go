// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/types"
)

// Remote is a client for an OCI registry repository. Each operation takes
// its own tag, digest, or descriptor.
type Remote struct {
	transport *ocitransport.Repository
}

// RemoteOptions configures transport and authentication for [NewRemote].
type RemoteOptions struct {
	// AllowPlainHTTP allows HTTP when the registry does not support HTTPS.
	AllowPlainHTTP bool
	// InsecureSkipTLSVerify disables verification of the registry's server certificate.
	InsecureSkipTLSVerify bool
	// RegistryTLS supplies trust roots and a client identity for the registry's
	// HTTPS origin. When set, the connection requires HTTPS.
	RegistryTLS *pki.GeneratedPKI
	// CredentialProvider supplies credentials. If nil, Zarf uses the Docker credential store.
	CredentialProvider credentials.Provider
	// UserAgent sets the User-Agent sent with registry requests.
	UserAgent string
	// Transport supplies HTTP transport settings such as a proxy. Zarf clones it
	// and applies the TLS verification option to the clone.
	Transport *http.Transport
	// RegistryClient supplies an HTTP client for registry requests. It owns
	// authentication, transport, and HTTP request retries. It takes precedence
	// over CredentialProvider, UserAgent, and Transport. It cannot be combined
	// with RegistryTLS or InsecureSkipTLSVerify. AllowPlainHTTP still uses an
	// anonymous probe. A nil client uses Zarf's client configuration.
	RegistryClient interface {
		Do(*http.Request) (*http.Response, error)
	}
	// ReadRetryPolicy decides whether to resume an interrupted, range-capable
	// blob read. Attempt starts at zero. A negative delay stops recovery with
	// the read error, and a returned error stops recovery with that error. The
	// policy can be called concurrently. A nil policy disables read recovery.
	ReadRetryPolicy func(attempt int, err error) (time.Duration, error)
	// CacheDir stores fetched content by digest. An empty path disables caching.
	CacheDir string
}

// NewRemote configures a client for a registry host and repository name.
// The registry may include a port, and the repository name may include a namespace.
func NewRemote(ctx context.Context, registry, name string, opts RemoteOptions) (*Remote, error) {
	transport, err := ocitransport.NewRepository(ctx, registry, name, ocitransport.RepositoryOptions{
		RemoteOptions: types.RemoteOptions{
			PlainHTTP:             opts.AllowPlainHTTP,
			InsecureSkipTLSVerify: opts.InsecureSkipTLSVerify,
		},
		RegistryTLS:        opts.RegistryTLS,
		CredentialProvider: opts.CredentialProvider,
		UserAgent:          opts.UserAgent,
		Transport:          opts.Transport,
		RegistryClient:     opts.RegistryClient,
		ReadRetryPolicy:    opts.ReadRetryPolicy,
		CacheDir:           opts.CacheDir,
	})
	if err != nil {
		return nil, err
	}
	return &Remote{transport: transport}, nil
}

// Resolve returns the manifest or index descriptor at a tag or digest.
// A missing reference returns an error matching [ErrNotFound].
func (r *Remote) Resolve(ctx context.Context, selector string) (ocispec.Descriptor, error) {
	return r.transport.ResolveDescriptor(ctx, selector)
}

// ResolvePlatform selects a manifest from the index at selector. A selector that
// directly identifies a manifest returns that manifest. An index without a
// match returns an error matching [ErrPlatformNotFound].
func (r *Remote) ResolvePlatform(ctx context.Context, selector string, platform ocispec.Platform) (ocispec.Descriptor, error) {
	return r.transport.Resolve(ctx, selector, &platform)
}

// FetchManifest returns the digest-verified bytes of a manifest or index at a
// tag or digest. A missing reference returns an error matching [ErrNotFound].
func (r *Remote) FetchManifest(ctx context.Context, selector string) ([]byte, error) {
	return r.transport.FetchManifest(ctx, selector)
}

// Fetcher opens OCI content by descriptor.
type Fetcher interface {
	Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error)
}

// Fetch opens content by descriptor. Reading to EOF verifies its size and
// digest. Interrupted reads of range-capable blobs can resume with
// [RemoteOptions.ReadRetryPolicy]. The caller must close the reader.
func (r *Remote) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	return r.transport.FetchVerified(ctx, desc)
}

// Exists reports whether the remote repository contains the described content.
func (r *Remote) Exists(ctx context.Context, desc ocispec.Descriptor) (bool, error) {
	return r.transport.Exists(ctx, desc)
}

// Predecessors returns descriptors for manifests that directly reference desc in the registry.
func (r *Remote) Predecessors(ctx context.Context, desc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	return r.transport.Predecessors(ctx, desc)
}

// Referrers calls fn for each page of registry referrers to desc. An empty
// artifactType matches all artifact types.
func (r *Remote) Referrers(ctx context.Context, desc ocispec.Descriptor, artifactType string, fn func([]ocispec.Descriptor) error) error {
	return r.transport.Referrers(ctx, desc, artifactType, fn)
}

// Push uploads a single blob, manifest, or index by digest. The body must
// match the descriptor's digest and size. Upload any referenced content first.
// Use [Remote.Tag] to publish a manifest or index under a tag. The caller
// remains responsible for closing body if it is also an [io.Closer].
func (r *Remote) Push(ctx context.Context, desc ocispec.Descriptor, body io.Reader) error {
	if _, ok := body.(io.Closer); ok {
		// Keep the HTTP transport from closing the caller's reader.
		body = io.NopCloser(body)
	}
	return r.transport.Push(ctx, desc, body)
}

// PushIndex uploads an OCI image index by digest and returns its descriptor.
// Its referenced manifests must already exist in this repository. Use
// [Remote.Tag] when the index is ready to publish under a tag.
func (r *Remote) PushIndex(ctx context.Context, index ocispec.Index) (ocispec.Descriptor, error) {
	data, err := json.Marshal(index)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	return r.transport.PushManifestByDigest(ctx, ocispec.MediaTypeImageIndex, data)
}

// PushIndexToTag publishes an OCI image index directly under tag and returns
// its descriptor. The registry may require the referenced manifests to exist.
func (r *Remote) PushIndexToTag(ctx context.Context, index ocispec.Index, tag string) (ocispec.Descriptor, error) {
	if err := ocitransport.ValidateTag(tag); err != nil {
		return ocispec.Descriptor{}, err
	}
	data, err := json.Marshal(index)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	return r.transport.PushManifest(ctx, tag, ocispec.MediaTypeImageIndex, data)
}

// Tag applies tag to an existing manifest or index in this repository.
func (r *Remote) Tag(ctx context.Context, desc ocispec.Descriptor, tag string) error {
	if err := ocitransport.ValidateTag(tag); err != nil {
		return err
	}
	return r.transport.Tag(ctx, desc, tag)
}
