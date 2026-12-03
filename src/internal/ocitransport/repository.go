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
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// Repository is a registry repository. Operations take artifact selectors separately.
type Repository struct {
	repo *remote.Repository
}

// RepositoryOptions configures transport and authentication to a registry.
type RepositoryOptions struct {
	types.RemoteOptions
	RegistryTLS        *pki.GeneratedPKI
	UserAgent          string
	CredentialProvider credentials.Provider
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
	client, transport, err := NewClient(&options.InsecureSkipTLSVerify)
	if err != nil {
		return nil, err
	}
	client.SetUserAgent(options.UserAgent)
	if err := ConfigureCredentials(client, options.CredentialProvider, logger.From(ctx)); err != nil {
		return nil, err
	}
	repo.Client = client
	switch {
	case options.RegistryTLS != nil:
		if err := ConfigureRegistryTLS(transport, host, *options.RegistryTLS); err != nil {
			return nil, err
		}
	case options.PlainHTTP:
		repo.PlainHTTP, err = ocischeme.From(ctx).UsePlainHTTP(ctx, host, ocischeme.ProbeOptions{
			InsecureSkipTLSVerify: options.InsecureSkipTLSVerify,
		})
		if err != nil {
			return nil, fmt.Errorf("could not resolve registry transport: %w", err)
		}
	}
	return &Repository{repo: repo}, nil
}

// WrapRepository uses the repository already configured by a legacy OCI client.
func WrapRepository(repo *remote.Repository) *Repository {
	return &Repository{repo: repo}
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
	if err == nil && desc.MediaType != ocispec.MediaTypeImageIndex {
		return desc, nil
	}
	if platform == nil {
		if err != nil {
			return r.ResolveDescriptor(ctx, selector)
		}
		return ocispec.Descriptor{}, fmt.Errorf("%q resolved to an image index, but no target platform was specified", selector)
	}

	desc, err = oras.Resolve(ctx, platformResolveTarget{r.repo}, selector, oras.ResolveOptions{TargetPlatform: platform})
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
	reader, err := r.repo.Fetch(ctx, desc)
	return reader, ClassifyError(err)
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

// PushManifest publishes manifest or index bytes under selector.
func (r *Repository) PushManifest(ctx context.Context, selector, mediaType string, data []byte) error {
	desc := content.NewDescriptorFromBytes(mediaType, data)
	return ClassifyError(r.repo.Manifests().PushReference(ctx, desc, bytes.NewReader(data), selector))
}

// Tag applies tag to an existing manifest or index.
func (r *Repository) Tag(ctx context.Context, desc ocispec.Descriptor, tag string) error {
	return ClassifyError(r.repo.Tag(ctx, desc, tag))
}
