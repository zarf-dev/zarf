// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/logger"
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
// digest. The caller must close the reader.
func (r *Remote) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	return r.transport.FetchVerified(ctx, desc)
}

// Exists reports whether the remote repository contains the described content.
func (r *Remote) Exists(ctx context.Context, desc ocispec.Descriptor) (bool, error) {
	return r.transport.Exists(ctx, desc)
}

// ContentSource provides OCI content for an upload. Its methods may be called concurrently.
type ContentSource interface {
	Fetcher
	Exists(ctx context.Context, desc ocispec.Descriptor) (bool, error)
}

// ContentTarget stores content by descriptor. Its methods may be called concurrently.
type ContentTarget interface {
	ContentSource
	Push(ctx context.Context, desc ocispec.Descriptor, body io.Reader) error
}

// PullGraph copies root and its dependencies to target. An existing descriptor
// in target is assumed to have all its dependencies. A nonpositive concurrency
// uses the default.
func (r *Remote) PullGraph(ctx context.Context, target ContentTarget, root ocispec.Descriptor, concurrency int) error {
	return ocitransport.CopyGraph(ctx, r, target, root, concurrency, logger.From(ctx))
}

// PushGraphOptions configures an upload with [Remote.PushGraph].
type PushGraphOptions struct {
	// Concurrency limits parallel uploads. Zero uses the default.
	Concurrency int
	// TotalBytes is the caller's estimated graph size, passed through to OnProgress.
	TotalBytes int64
	// OnProgress, if set, periodically receives bytes read for upload and TotalBytes.
	OnProgress func(bytesRead, totalBytes int64)
}

// PushGraph uploads root and its dependencies by digest. Call [Remote.Tag]
// to publish the uploaded root under a tag.
func (r *Remote) PushGraph(ctx context.Context, source ContentSource, root ocispec.Descriptor, opts PushGraphOptions) error {
	return r.transport.PushGraph(ctx, source, root, opts.Concurrency, logger.From(ctx), opts.TotalBytes, opts.OnProgress)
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

// Tag applies tag to an existing manifest or index in this repository.
func (r *Remote) Tag(ctx context.Context, desc ocispec.Descriptor, tag string) error {
	if err := ocitransport.ValidateTag(tag); err != nil {
		return err
	}
	return r.transport.Tag(ctx, desc, tag)
}
