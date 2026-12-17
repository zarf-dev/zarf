// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package oci provides Zarf's OCI registry client and descriptor helpers using ORAS Go v3.
package oci

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"sync"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/pki"
)

// DefaultConcurrency is the maximum number of concurrent copy tasks by default.
const DefaultConcurrency = 6

// Remote provides access to a repository in an OCI registry.
type Remote struct {
	repo           *remote.Repository
	ref            ref.Reference
	cache          content.Storage
	rootMu         sync.Mutex
	root           *rootSnapshot
	targetPlatform *ocispec.Platform
	retryPolicy    retry.Policy
}

// RemoteOptions configures an OCI repository client. The zero value uses HTTPS,
// the default HTTP transport, and Docker credentials.
type RemoteOptions struct {
	// PlainHTTP uses HTTP for the registry connection. RegistryTLS requires HTTPS.
	PlainHTTP bool
	// Transport supplies the base HTTP transport. It is cloned before use.
	// Nil uses http.DefaultTransport.
	Transport *http.Transport
	// InsecureSkipTLSVerify overrides the base transport's TLS verification setting.
	// False enables verification.
	InsecureSkipTLSVerify bool
	// RegistryTLS supplies trust roots and a client identity for the registry's HTTPS
	// origin. The client requires HTTPS for all requests and uses the base transport
	// for other origins.
	RegistryTLS *pki.GeneratedPKI
	// CredentialFunc supplies registry credentials. Nil uses the Docker credential store.
	CredentialFunc credentials.CredentialFunc
	// UserAgent identifies the client. An empty value uses "oras-go".
	UserAgent string
	// Cache stores fetched OCI blobs. Nil disables caching.
	Cache content.Storage
	// BlobUploadChunkSize sets the target chunk size in bytes for blob uploads.
	// Only larger blobs are chunked. Zero disables chunking.
	BlobUploadChunkSize int64
	// RetryPolicy configures HTTP retries and resumable blob reads. Nil uses
	// the ORAS default HTTP retry policy and disables read recovery.
	//
	// On policy-approved read failures, the returned reader automatically continues
	// after the bytes already returned to the caller. If recovery fails or retries
	// are exhausted, Read returns an error.
	//
	// Read recovery requires range-capable blobs and lasts only for one reader.
	// Manifest bodies, destination uploads, and later processes are not resumed.
	//
	// The policy may be called concurrently. For read failures, the response is nil.
	RetryPolicy retry.Policy
}

// NewRemote configures an OCI repository client for ref and platform.
// Setup logs use ctx. Copy logs use the context of the copy operation.
func NewRemote(ctx context.Context, ref ref.Reference, platform ocispec.Platform, options RemoteOptions) (*Remote, error) {
	if err := ValidateBlobUploadChunkSize(options.BlobUploadChunkSize); err != nil {
		return nil, err
	}
	if err := ref.Validate(); err != nil {
		return nil, fmt.Errorf("invalid OCI reference %q: %w", ref, err)
	}
	repo, err := remote.NewRepository(ref.Registry() + "/" + ref.Repository())
	if err != nil {
		return nil, err
	}

	transport := options.Transport
	if transport == nil {
		var ok bool
		transport, ok = http.DefaultTransport.(*http.Transport)
		if !ok || transport == nil {
			return nil, fmt.Errorf("default HTTP transport is not a non-nil *http.Transport")
		}
	}
	transport = transport.Clone()
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.InsecureSkipVerify = options.InsecureSkipTLSVerify

	retryTransport := retry.NewTransport(transport)
	if policy := options.RetryPolicy; policy != nil {
		retryTransport.Policy = func() retry.Policy { return policy }
	}

	userAgent := options.UserAgent
	if userAgent == "" {
		userAgent = "oras-go"
	}
	client := &auth.Client{
		Client:         &http.Client{Transport: retryTransport},
		Header:         http.Header{"User-Agent": {userAgent}},
		Cache:          auth.NewCache(),
		CredentialFunc: options.CredentialFunc,
	}
	client.TokenFetcher = auth.NewCompositeTokenFetcher(client.Client, client.Header, client.ClientID, true)
	if client.CredentialFunc == nil {
		credStore, err := credentials.NewStoreFromDocker(credentials.StoreOptions{IgnoreDefaultNativeStore: true})
		if err != nil {
			return nil, fmt.Errorf("failed to get credentials: %w", err)
		}
		client.CredentialFunc = remote.NewCredentialFunc(credStore)
		// FIXME: debugcontext
		logger.From(ctx).DebugContext(ctx, "gathering credentials from default Docker config file", "credentialsConfigured", credStore.IsAuthConfigured())
	}
	if options.RegistryTLS != nil {
		retryTransport.Base, err = registryTLSTransport(transport, ref.Host(), *options.RegistryTLS)
		if err != nil {
			return nil, err
		}
	}
	repo.Registry.PlainHTTP = options.PlainHTTP && options.RegistryTLS == nil
	repo.Registry.Client = client
	repo.MaxChunkSize = options.BlobUploadChunkSize

	return &Remote{
		repo:           repo,
		ref:            ref,
		cache:          options.Cache,
		targetPlatform: &platform,
		retryPolicy:    options.RetryPolicy,
	}, nil
}

// ValidateBlobUploadChunkSize checks that an OCI blob upload chunk size is non-negative.
func ValidateBlobUploadChunkSize(size int64) error {
	if size < 0 {
		return errors.New("blob upload chunk size cannot be negative")
	}
	return nil
}

// Repo gives you access to the underlying remote repository
func (o *Remote) Repo() *remote.Repository {
	return o.repo
}

// Reference returns the artifact reference configured for the remote, including its tag or digest.
func (o *Remote) Reference() ref.Reference {
	return o.ref
}
