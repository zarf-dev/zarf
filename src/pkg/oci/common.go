// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"oras.land/oras-go/v2/content"
	ociDirectory "oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"
)

const (
	// MultiOS is the OS used for multi-platform packages
	MultiOS = ocipackage.MultiOS
)

// OrasRemote is a wrapper around the Oras remote repository.
type OrasRemote struct {
	repo               *remote.Repository
	registryClient     remote.Client
	cache              content.Storage
	credentialProvider credentials.Provider
	root               *Manifest
	progTransport      *retry.Transport
	targetPlatform     *ocispec.Platform
	insecureSkipVerify *bool
	log                *slog.Logger
	retryPolicy        retry.Policy
	registryTLS        *pki.GeneratedPKI
}

// Modifier is a function that modifies an OrasRemote
type Modifier func(*OrasRemote)

// WithCredentialFunc sets fn as the source of registry credentials.
// If fn is nil, the Docker credential store is used instead.
//
// Deprecated: Use [WithCredentialProvider].
func WithCredentialFunc(fn auth.CredentialFunc) Modifier {
	return WithCredentialProvider(ocitransport.AdaptCredentialFunc(fn))
}

// WithCredentialProvider sets provider as the source of registry credentials.
// If provider is nil, the Docker credential store is used instead.
func WithCredentialProvider(provider credentials.Provider) Modifier {
	return func(o *OrasRemote) { o.credentialProvider = provider }
}

// WithRegistryClient uses a caller-configured HTTP client for registry requests.
// The client owns credentials, user agent, transport, and HTTP retries. It
// takes precedence over [WithCredentialProvider], [WithUserAgent], and [WithTransport].
// It cannot be combined with [WithRegistryTLS] or [WithInsecureSkipVerify].
// A nil client uses Zarf's client configuration.
func WithRegistryClient(client interface {
	Do(*http.Request) (*http.Response, error)
}) Modifier {
	return func(o *OrasRemote) { o.registryClient = client }
}

// WithPlainHTTP sets the plain HTTP flag for the remote
func WithPlainHTTP(plainHTTP bool) Modifier {
	return func(o *OrasRemote) { o.repo.PlainHTTP = plainHTTP }
}

// WithInsecureSkipVerify sets the insecure TLS flag for the remote.
// An explicit value takes precedence over WithTransport regardless of modifier order.
func WithInsecureSkipVerify(insecure bool) Modifier {
	return func(o *OrasRemote) {
		o.insecureSkipVerify = &insecure
		transport, ok := o.progTransport.Base.(*http.Transport)
		if ok {
			transport = transport.Clone()
			ocitransport.SetInsecureSkipVerify(transport, insecure)
			o.progTransport.Base = transport
			return
		}
		if o.log != nil {
			o.log.Warn("unable to set WithInsecureSkipVerify, base transport is not an http.Transport")
		}
	}
}

// WithTransport sets the HTTP transport for the remote.
func WithTransport(transport *http.Transport) Modifier {
	return func(o *OrasRemote) {
		if transport == nil {
			return
		}
		transport = transport.Clone()
		if o.insecureSkipVerify != nil {
			ocitransport.SetInsecureSkipVerify(transport, *o.insecureSkipVerify)
		}
		o.progTransport.Base = transport
	}
}

// WithRegistryTLS applies trust roots and a client identity to the registry's
// HTTPS origin. The client requires HTTPS for all requests and uses the base
// transport for other origins.
func WithRegistryTLS(opts *pki.GeneratedPKI) Modifier {
	return func(o *OrasRemote) { o.registryTLS = opts }
}

// WithUserAgent sets the user agent for the remote
func WithUserAgent(userAgent string) Modifier {
	return func(o *OrasRemote) {
		client, ok := o.repo.Client.(*auth.Client)
		if ok {
			client.SetUserAgent(userAgent)
			return
		}
		if o.log != nil {
			o.log.Warn("unable to set WithUserAgent, client is not an auth.Client")
		}
	}
}

// WithLogger sets the logger for the remote
func WithLogger(logger *slog.Logger) Modifier {
	return func(o *OrasRemote) { o.log = logger }
}

// WithCache sets the cache for the remote.
//
// Deprecated: Use [WithCacheDir] to configure an on-disk cache.
func WithCache(cache content.Storage) Modifier {
	return func(o *OrasRemote) { o.cache = cache }
}

// WithCacheDir configures an on-disk cache at dir
func WithCacheDir(dir string) (Modifier, error) {
	if dir == "" {
		return nil, errors.New("cache directory is required")
	}
	storage, err := ociDirectory.NewStorage(dir)
	if err != nil {
		return nil, err
	}
	return func(o *OrasRemote) { o.cache = storage }, nil
}

// WithRetryPolicy configures HTTP retries and resumable blob reads.
// Nil keeps default HTTP retries and disables read recovery.
// With [WithRegistryClient], the policy only applies to read recovery.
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
	return func(o *OrasRemote) {
		o.retryPolicy = policy
		o.progTransport.Policy = nil
		if policy != nil {
			o.progTransport.Policy = func() retry.Policy { return policy }
		}
	}
}

// PlatformForArch sets the target architecture for the remote
func PlatformForArch(arch string) ocispec.Platform {
	return ocipackage.PlatformForArch(arch)
}

// NewOrasRemote returns an oras remote repository client and context for the given url.
//
// Registry credentials come from the Docker credential store by default.
// Use [WithCredentialProvider] to provide a different credential source or
// [WithRegistryClient] to supply an HTTP client.
func NewOrasRemote(url string, platform ocispec.Platform, modifiers ...Modifier) (*OrasRemote, error) {
	ref, err := registry.ParseReference(strings.TrimPrefix(url, helpers.OCIURLPrefix))
	if err != nil {
		return nil, fmt.Errorf("failed to parse OCI reference %q: %w", url, err)
	}
	client, progTransport, err := ocitransport.NewClient(nil)
	if err != nil {
		return nil, err
	}
	o := &OrasRemote{
		repo:           &remote.Repository{Client: client},
		progTransport:  progTransport,
		targetPlatform: &platform,
		log:            slog.Default(),
	}
	for _, modifier := range modifiers {
		modifier(o)
	}
	if err := o.setRepository(ref); err != nil {
		return nil, err
	}
	if o.registryTLS != nil {
		if err := ocitransport.ConfigureRegistryTLS(o.progTransport, o.repo.Reference.Host(), *o.registryTLS); err != nil {
			return nil, err
		}
		o.repo.PlainHTTP = false
		o.registryTLS = nil
	}
	return o, nil
}

// Repo gives access to the underlying ORAS repository.
//
// Deprecated: Use [ociv2.NewRemote] for registry operations or the package and
// component publishing APIs. On an existing OrasRemote, use [OrasRemote.Reference]
// for the current reference and its read and publishing methods for OCI artifacts.
func (o *OrasRemote) Repo() *remote.Repository {
	return o.repo
}

// Reference returns the remote's current OCI reference.
func (o *OrasRemote) Reference() ociv2.Reference {
	ref := o.repo.Reference
	tag, digest := ocitransport.SplitLegacySelector(ref.Reference)
	return ociv2.Reference{Registry: ref.Registry, Repository: ref.Repository, Tag: tag, Digest: digest}
}

// Log gives you access to the OrasRemote logger
func (o *OrasRemote) Log() *slog.Logger {
	return o.log
}

// setRepository sets the repository for the remote as well as the auth client.
func (o *OrasRemote) setRepository(ref registry.Reference) error {
	o.root = nil

	ref.Registry = ocitransport.RegistryHost(ref.Registry)
	o.repo.Reference = ref
	if o.registryClient != nil {
		if o.registryTLS != nil || o.insecureSkipVerify != nil {
			return errors.New("a custom registry client cannot be combined with registry TLS settings")
		}
		o.repo.Client = o.registryClient
		return nil
	}
	client, ok := o.repo.Client.(*auth.Client)
	if !ok {
		return fmt.Errorf("repository client is not an auth client")
	}

	return ocitransport.ConfigureCredentials(client, o.credentialProvider, o.log)
}
