// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/cache"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	ocistore "oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// Repository is a registry repository. Operations take artifact selectors separately.
type Repository struct {
	repo   *remote.Repository
	source oras.ReadOnlyTarget
}

// RepositoryOptions configures transport and authentication to a registry.
type RepositoryOptions struct {
	types.RemoteOptions
	RegistryTLS        *pki.GeneratedPKI
	UserAgent          string
	CredentialProvider credentials.Provider
	Transport          *http.Transport
	RegistryClient     remote.Client
	ReadRetryPolicy    func(int, error) (time.Duration, error)
	CacheDir           string
}

// NewRepository opens a repository with the configured credentials.
func NewRepository(ctx context.Context, host, name string, options RepositoryOptions) (*Repository, error) {
	if err := ValidateReference(host, name, "", ""); err != nil {
		return nil, err
	}
	host = RegistryHost(host)
	repo, err := remote.NewRepository(host + "/" + name)
	if err != nil {
		return nil, ClassifyError(err)
	}
	probeTransport, err := configureRepositoryClient(ctx, repo, options)
	if err != nil {
		return nil, err
	}
	if options.RegistryTLS == nil && options.PlainHTTP {
		repo.PlainHTTP, err = ocischeme.From(ctx).UsePlainHTTP(ctx, host, ocischeme.ProbeOptions{
			InsecureSkipTLSVerify: options.InsecureSkipTLSVerify,
			Transport:             probeTransport,
		})
		if err != nil {
			return nil, fmt.Errorf("could not resolve registry transport: %w", err)
		}
	}

	source := WithReadRetry(repo, options.ReadRetryPolicy)
	if options.CacheDir != "" {
		store, err := ocistore.NewStorage(options.CacheDir)
		if err != nil {
			return nil, err
		}
		source = cache.New(source, store)
	}
	return &Repository{repo: repo, source: source}, nil
}

func configureRepositoryClient(ctx context.Context, repo *remote.Repository, options RepositoryOptions) (http.RoundTripper, error) {
	if options.RegistryClient != nil {
		if options.RegistryTLS != nil || options.InsecureSkipTLSVerify {
			return nil, errors.New("a custom registry client cannot be combined with registry TLS settings")
		}
		repo.Client = options.RegistryClient
		return nil, nil
	}

	client, transport, err := NewClient(&options.InsecureSkipTLSVerify)
	if err != nil {
		return nil, err
	}
	var probeTransport http.RoundTripper
	if options.Transport != nil {
		base := options.Transport.Clone()
		SetInsecureSkipVerify(base, options.InsecureSkipTLSVerify)
		transport.Base = base
		probeTransport = base
	}
	client.SetUserAgent(options.UserAgent)
	if err := ConfigureCredentials(client, options.CredentialProvider, logger.From(ctx)); err != nil {
		return nil, err
	}
	repo.Client = client
	if options.RegistryTLS != nil {
		if err := ConfigureRegistryTLS(transport, repo.Reference.Registry, *options.RegistryTLS); err != nil {
			return nil, err
		}
	}
	return probeTransport, nil
}

// WrapRepository uses the repository already configured by a legacy OCI client.
func WrapRepository(repo *remote.Repository) *Repository {
	return &Repository{repo: repo, source: repo}
}

// RegistryHost returns the connection address for a registry.
func RegistryHost(host string) string {
	if host == "docker.io" {
		return "registry-1.docker.io"
	}
	return host
}

// NewClient constructs the default auth client and retry transport.
func NewClient(insecureSkipVerify *bool) (*auth.Client, *retry.Transport, error) {
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, nil, fmt.Errorf("http.DefaultTransport is not an *http.Transport, something mutated global net/http variables")
	}
	base := defaultTransport.Clone()
	if insecureSkipVerify != nil {
		SetInsecureSkipVerify(base, *insecureSkipVerify)
	}
	transport := retry.NewTransport(base)
	client := &auth.Client{
		Client: &http.Client{Transport: transport},
		Header: http.Header{"User-Agent": {"oras-go"}},
		Cache:  auth.NewCache(),
	}
	return client, transport, nil
}

// NewRegistryTransport sets the TLS verification policy and response-header
// timeout used by image transfers and Docker-authenticated registry clients.
func NewRegistryTransport(insecureSkipTLSVerify bool, responseHeaderTimeout time.Duration) (*retry.Transport, error) {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("could not get default transport")
	}
	transport = transport.Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: insecureSkipTLSVerify}
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	return retry.NewTransport(transport), nil
}

// SetInsecureSkipVerify sets certificate verification on an owned transport.
func SetInsecureSkipVerify(transport *http.Transport, insecure bool) {
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.InsecureSkipVerify = insecure
}

// ResolveDescriptor returns the descriptor at selector, including an index.
func (r *Repository) ResolveDescriptor(ctx context.Context, selector string) (ocispec.Descriptor, error) {
	desc, err := r.repo.Resolve(ctx, selector)
	return desc, ClassifyError(err)
}

// Resolve selects the manifest for platform if the selector resolves to an index.
func (r *Repository) Resolve(ctx context.Context, selector string, platform *ocispec.Platform) (ocispec.Descriptor, error) {
	desc, err := r.ResolveDescriptor(ctx, selector)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	const dockerManifestList = "application/vnd.docker.distribution.manifest.list.v2+json"
	if desc.MediaType != ocispec.MediaTypeImageIndex && desc.MediaType != dockerManifestList {
		return desc, nil
	}
	if platform == nil {
		return ocispec.Descriptor{}, fmt.Errorf("%q resolved to an image index, but no target platform was specified", selector)
	}

	desc, err = oras.Resolve(ctx, platformResolveTarget{r.repo}, desc.Digest.String(), oras.ResolveOptions{TargetPlatform: platform})
	if errors.Is(err, errdef.ErrNotFound) && !errors.Is(err, ErrNotFound) {
		// Repository misses are already classified by the target. ORAS uses its
		// own not-found error when platform selection fails.
		return desc, classifiedError{category: ErrPlatformNotFound, cause: ClassifyError(err)}
	}
	return desc, ClassifyError(err)
}

// platformResolveTarget classifies errors while ORAS is fetching data for platform selection.
type platformResolveTarget struct {
	*remote.Repository
}

func (t platformResolveTarget) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	reader, err := t.Repository.Fetch(ctx, desc)
	return reader, ClassifyError(err)
}

func (t platformResolveTarget) FetchReference(ctx context.Context, selector string) (ocispec.Descriptor, io.ReadCloser, error) {
	desc, reader, err := t.Repository.FetchReference(ctx, selector)
	return desc, reader, ClassifyError(err)
}

// Fetch opens the content identified by desc.
func (r *Repository) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	reader, err := r.source.Fetch(ctx, desc)
	return reader, ClassifyError(err)
}

// Exists checks for content in the remote repository.
func (r *Repository) Exists(ctx context.Context, desc ocispec.Descriptor) (bool, error) {
	exists, err := r.repo.Exists(ctx, desc)
	return exists, ClassifyError(err)
}

// Predecessors returns descriptors that directly reference desc in the registry.
func (r *Repository) Predecessors(ctx context.Context, desc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	predecessors, err := r.repo.Predecessors(ctx, desc)
	return predecessors, ClassifyError(err)
}

// Referrers visits each page of registry referrers matching artifactType.
func (r *Repository) Referrers(ctx context.Context, desc ocispec.Descriptor, artifactType string, fn func([]ocispec.Descriptor) error) error {
	return ClassifyError(r.repo.Referrers(ctx, desc, artifactType, fn))
}

// FetchManifest fetches and verifies manifest or index bytes by selector.
func (r *Repository) FetchManifest(ctx context.Context, selector string) (_ []byte, err error) {
	desc, reader, err := r.repo.FetchReference(ctx, selector)
	if err != nil {
		return nil, ClassifyError(err)
	}
	defer func() {
		if closeErr := reader.Close(); err == nil {
			err = closeErr
		}
	}()
	data, err := content.ReadAll(reader, desc)
	return data, ClassifyError(err)
}

// ManifestExists checks for a manifest or index by selector.
func (r *Repository) ManifestExists(ctx context.Context, selector string) (bool, error) {
	_, err := r.ResolveDescriptor(ctx, selector)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// PushManifest publishes manifest or index bytes under selector and returns its descriptor.
func (r *Repository) PushManifest(ctx context.Context, selector, mediaType string, data []byte) (ocispec.Descriptor, error) {
	desc := content.NewDescriptorFromBytes(mediaType, data)
	if err := r.repo.Manifests().PushReference(ctx, desc, bytes.NewReader(data), selector); err != nil {
		return ocispec.Descriptor{}, ClassifyError(err)
	}
	return desc, nil
}

// Tag applies tag to an existing manifest or index.
func (r *Repository) Tag(ctx context.Context, desc ocispec.Descriptor, tag string) error {
	return ClassifyError(r.repo.Tag(ctx, desc, tag))
}
