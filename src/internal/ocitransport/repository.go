// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// Repository is a registry repository. Operations take artifact selectors separately.
type Repository struct {
	repo *remote.Repository
}

// NewRepository opens a repository using Docker credentials.
func NewRepository(ctx context.Context, host, name, userAgent string, options types.RemoteOptions, registryTLS *pki.GeneratedPKI) (*Repository, error) {
	if err := ValidateReference(host, name, ""); err != nil {
		return nil, err
	}
	host = RegistryHost(host)
	repo, err := remote.NewRepository(host + "/" + name)
	if err != nil {
		return nil, classifyError(err)
	}
	client, transport, err := NewClient(&options.InsecureSkipTLSVerify)
	if err != nil {
		return nil, err
	}
	client.SetUserAgent(userAgent)
	if err := ConfigureCredentials(client, nil, logger.From(ctx)); err != nil {
		return nil, err
	}
	repo.Client = client
	switch {
	case registryTLS != nil:
		if err := ConfigureRegistryTLS(transport, host, *registryTLS); err != nil {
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

// ConfigureCredentials installs the credential function or the default Docker store.
func ConfigureCredentials(client *auth.Client, credential auth.CredentialFunc, log *slog.Logger) error {
	if credential != nil {
		client.Credential = credential
		return nil
	}
	store, err := credentials.NewStoreFromDocker(credentials.StoreOptions{})
	if err != nil {
		return fmt.Errorf("failed to get credentials: %w", err)
	}
	client.Credential = credentials.Credential(store)
	if log != nil {
		log.Debug("gathering credentials from default Docker config file", "credentialsConfigured", store.IsAuthConfigured())
	}
	return nil
}

// SetInsecureSkipVerify sets certificate verification on an owned transport.
func SetInsecureSkipVerify(transport *http.Transport, insecure bool) {
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.InsecureSkipVerify = insecure
}

// Resolve selects the manifest for platform if the selector resolves to an index.
func (r *Repository) Resolve(ctx context.Context, selector string, platform *ocispec.Platform) (ocispec.Descriptor, error) {
	desc, err := r.repo.Resolve(ctx, selector)
	if err == nil && desc.MediaType != ocispec.MediaTypeImageIndex {
		return desc, nil
	}
	if platform == nil && desc.MediaType == ocispec.MediaTypeImageIndex {
		return ocispec.Descriptor{}, fmt.Errorf("%q resolved to an image index, but no target platform was specified", selector)
	}
	desc, err = oras.Resolve(ctx, r.repo, selector, oras.ResolveOptions{TargetPlatform: platform})
	return desc, classifyError(err)
}

// FetchManifest fetches and verifies manifest or index bytes by selector.
func (r *Repository) FetchManifest(ctx context.Context, selector string) (_ []byte, err error) {
	desc, reader, err := r.repo.FetchReference(ctx, selector)
	if err != nil {
		return nil, classifyError(err)
	}
	defer func() {
		if closeErr := reader.Close(); err == nil {
			err = closeErr
		}
	}()
	data, err := content.ReadAll(reader, desc)
	return data, classifyError(err)
}

// ManifestExists checks for a manifest or index by selector.
func (r *Repository) ManifestExists(ctx context.Context, selector string) (bool, error) {
	_, err := r.repo.Resolve(ctx, selector)
	if errors.Is(err, errdef.ErrNotFound) {
		return false, nil
	}
	return err == nil, classifyError(err)
}

// PushManifest publishes manifest or index bytes under selector.
func (r *Repository) PushManifest(ctx context.Context, selector, mediaType string, data []byte) error {
	desc := content.NewDescriptorFromBytes(mediaType, data)
	return classifyError(r.repo.Manifests().PushReference(ctx, desc, bytes.NewReader(data), selector))
}
