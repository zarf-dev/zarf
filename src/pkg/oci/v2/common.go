// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ociv2 provides Zarf's OCI registry client and descriptor helpers using ORAS Go v3.
package ociv2

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"sync"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	ocistore "github.com/oras-project/oras-go/v3/content/oci"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/pki"
)

const (
	// DefaultConcurrency is the maximum number of concurrent copy tasks by default.
	DefaultConcurrency = 6
	// MultiOS is the OS used for multi-platform packages
	MultiOS = "multi"
)

// OrasRemote is a wrapper around the Oras remote repository.
type OrasRemote struct {
	repo               *remote.Repository
	ref                ociref.Reference
	cache              content.Storage
	credentialFunc     credentials.CredentialFunc
	rootMu             sync.Mutex
	root               *rootSnapshot
	progTransport      *retry.Transport
	targetPlatform     *ocispec.Platform
	insecureSkipVerify *bool
	retryPolicy        retry.Policy
	registryTLS        *pki.GeneratedPKI
}

// Modifier configures an OrasRemote using the constructor's context. An error stops construction.
type Modifier func(context.Context, *OrasRemote) error

// WithCredentialFunc sets fn as the source of registry credentials.
// If fn is nil, the Docker credential store is used instead.
func WithCredentialFunc(fn credentials.CredentialFunc) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		o.credentialFunc = fn
		return nil
	}
}

// WithPlainHTTP sets the plain HTTP flag for the remote
func WithPlainHTTP(plainHTTP bool) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		o.repo.Registry.PlainHTTP = plainHTTP
		return nil
	}
}

// WithInsecureSkipVerify sets the insecure TLS flag for the remote.
// An explicit value takes precedence over WithTransport regardless of modifier order.
// Construction fails if the base transport cannot be configured.
func WithInsecureSkipVerify(insecure bool) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		transport, ok := o.progTransport.Base.(*http.Transport)
		if !ok || transport == nil {
			return fmt.Errorf("TLS verification setting requires a non-nil *http.Transport")
		}
		transport = transport.Clone()
		applyInsecureSkipVerify(transport, insecure)
		o.progTransport.Base = transport
		o.insecureSkipVerify = &insecure
		return nil
	}
}

// WithTransport sets the HTTP transport for the remote.
func WithTransport(transport *http.Transport) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		if transport == nil {
			return nil
		}
		transport = transport.Clone()
		if o.insecureSkipVerify != nil {
			applyInsecureSkipVerify(transport, *o.insecureSkipVerify)
		}
		o.progTransport.Base = transport
		return nil
	}
}

// WithRegistryTLS applies trust roots and a client identity to the registry's
// HTTPS origin. The client requires HTTPS for all requests and uses the base
// transport for other origins.
func WithRegistryTLS(opts *pki.GeneratedPKI) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		o.registryTLS = opts
		return nil
	}
}

// WithUserAgent sets the user agent for the remote
func WithUserAgent(userAgent string) Modifier {
	return func(ctx context.Context, o *OrasRemote) error {
		client, ok := o.repo.Registry.Client.(*auth.Client)
		if ok {
			client.SetUserAgent(userAgent)
			return nil
		}
		logger.From(ctx).WarnContext(ctx, "unable to set WithUserAgent, client is not an auth.Client")
		return nil
	}
}

// WithCache sets the cache for the remote
func WithCache(cache content.Storage) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		o.cache = cache
		return nil
	}
}

// WithCacheDir stores fetched OCI blobs in dir. An empty directory disables caching.
func WithCacheDir(dir string) Modifier {
	if dir == "" {
		return WithCache(nil)
	}
	return func(_ context.Context, o *OrasRemote) error {
		cache, err := ocistore.NewStorage(dir)
		if err != nil {
			return fmt.Errorf("failed to open OCI cache: %w", err)
		}
		o.cache = cache
		return nil
	}
}

// WithRetryPolicy configures HTTP retries and resumable blob reads.
// Nil uses the ORAS default HTTP retry policy and disables read recovery.
//
// On policy-approved read failures, the returned reader automatically continues
// after the bytes already returned to the caller. If recovery fails or retries
// are exhausted, Read returns an error.
//
// Read recovery requires range-capable blobs and lasts only for one reader.
// Manifest bodies, destination uploads, and later processes are not resumed.
//
// The policy may be called concurrently. For read failures, the response is nil.
func WithRetryPolicy(policy retry.Policy) Modifier {
	return func(_ context.Context, o *OrasRemote) error {
		o.retryPolicy = policy
		o.progTransport.Policy = nil
		if policy != nil {
			o.progTransport.Policy = func() retry.Policy { return policy }
		}
		return nil
	}
}

// PlatformForArch sets the target architecture for the remote
func PlatformForArch(arch string) ocispec.Platform {
	return ocispec.Platform{
		OS:           MultiOS,
		Architecture: arch,
	}
}

// NewOrasRemote configures an OCI repository client for ref and platform.
// Modifiers run in the order supplied and construction stops at the first error.
// Setup logs use ctx. Copy logs use the context of the copy operation.
//
// Registry credentials come from the Docker credential store by default.
// Use WithCredentialFunc to provide a different credential source.
func NewOrasRemote(ctx context.Context, ref ociref.Reference, platform ocispec.Platform, modifiers ...Modifier) (*OrasRemote, error) {
	if err := ref.Validate(); err != nil {
		return nil, fmt.Errorf("invalid OCI reference %q: %w", ref, err)
	}
	repo, err := remote.NewRepository(ref.Registry + "/" + ref.Repository)
	if err != nil {
		return nil, err
	}
	ref.Registry = repo.Registry.Reference.Registry
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("http.DefaultTransport is not an *http.Transport, something mutated global net/http variables")
	}
	progTransport := retry.NewTransport(defaultTransport.Clone())
	client := &auth.Client{
		Client: &http.Client{Transport: progTransport},
		Header: http.Header{"User-Agent": {"oras-go"}},
		Cache:  auth.NewCache(),
	}
	repo.Registry.Client = client
	o := &OrasRemote{
		repo:           repo,
		ref:            ref,
		progTransport:  progTransport,
		targetPlatform: &platform,
	}
	for _, modifier := range modifiers {
		if err := modifier(ctx, o); err != nil {
			return nil, err
		}
	}
	client.TokenFetcher = auth.NewCompositeTokenFetcher(client.Client, client.Header, client.ClientID, true)
	client.CredentialFunc = o.credentialFunc
	if client.CredentialFunc == nil {
		credStore, err := credentials.NewStoreFromDocker(credentials.StoreOptions{IgnoreDefaultNativeStore: true})
		if err != nil {
			return nil, fmt.Errorf("failed to get credentials: %w", err)
		}
		client.CredentialFunc = remote.NewCredentialFunc(credStore)
		logger.From(ctx).DebugContext(ctx, "gathering credentials from default Docker config file", "credentialsConfigured", credStore.IsAuthConfigured())
	}
	if o.registryTLS != nil {
		if err := o.configureRegistryTLS(*o.registryTLS); err != nil {
			return nil, err
		}
		o.registryTLS = nil
	}
	return o, nil
}

// Repo gives you access to the underlying remote repository
func (o *OrasRemote) Repo() *remote.Repository {
	return o.repo
}

// Reference returns the artifact reference configured for the remote, including its tag or digest.
func (o *OrasRemote) Reference() ociref.Reference {
	return o.ref
}

// applyInsecureSkipVerify sets InsecureSkipVerify on the TLSClientConfig
func applyInsecureSkipVerify(transport *http.Transport, insecure bool) {
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.InsecureSkipVerify = insecure
}
