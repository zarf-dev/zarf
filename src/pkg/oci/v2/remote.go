// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"errors"
	"io"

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

// FetchManifest returns the digest-verified bytes of a manifest or index at a
// tag or digest. A missing reference returns an error matching [ErrNotFound].
func (r *Remote) FetchManifest(ctx context.Context, selector string) ([]byte, error) {
	return r.transport.FetchManifest(ctx, selector)
}

// ContentSource provides OCI content for an upload. Its methods may be called concurrently.
type ContentSource interface {
	Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error)
	Exists(ctx context.Context, desc ocispec.Descriptor) (bool, error)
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

// PushUpdatedIndex uploads an OCI image index by digest and returns its descriptor.
// It uses baseTag to read the existing index and starts a new one if the tag is
// missing. It returns an error if the tag points to another media type or the
// index fails verification.
// It replaces the first entry with the same architecture as manifest.Platform,
// or appends manifest if there is no match. The manifest must already exist in
// this repository and have a platform with a nonempty architecture.
//
// Use [Remote.Tag] when the new index is ready to publish under a tag.
func (r *Remote) PushUpdatedIndex(ctx context.Context, baseTag string, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	if err := ocitransport.ValidateTag(baseTag); err != nil {
		return ocispec.Descriptor{}, err
	}
	if manifest.Platform == nil || manifest.Platform.Architecture == "" {
		return ocispec.Descriptor{}, errors.New("manifest platform architecture is required")
	}
	return r.transport.PushUpdatedIndex(ctx, baseTag, *manifest.Platform, manifest)
}

// Tag applies tag to an existing manifest or index in this repository.
func (r *Remote) Tag(ctx context.Context, desc ocispec.Descriptor, tag string) error {
	if err := ocitransport.ValidateTag(tag); err != nil {
		return err
	}
	return r.transport.Tag(ctx, desc, tag)
}
