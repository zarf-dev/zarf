// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/zarf-dev/zarf/src/pkg/logger"
	ocicredentials "github.com/zarf-dev/zarf/src/pkg/oci/credentials"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
)

// NewDockerAuthClient creates a client with Docker credentials and a shared token cache.
func NewDockerAuthClient(ctx context.Context, insecureSkipTLSVerify bool, responseHeaderTimeout time.Duration, preAuthHosts map[string]struct{}) (*auth.Client, error) {
	store, err := credentials.NewStoreFromDocker(credentials.StoreOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get credentials: %w", err)
	}
	transport, err := NewRegistryTransport(insecureSkipTLSVerify, responseHeaderTimeout)
	if err != nil {
		return nil, err
	}
	client := &auth.Client{
		Client:     &http.Client{Transport: transport},
		Cache:      auth.NewCache(),
		Credential: credentials.Credential(store),
	}

	authConfigured := store.IsAuthConfigured()
	logger.From(ctx).Debug("gathering credentials from default Docker config file", "credentialsConfigured", authConfigured)
	if authConfigured {
		// Authenticate serially so helpers that open a browser can warm the
		// token cache before concurrent registry requests start.
		for host := range preAuthHosts {
			if host == "" {
				continue
			}
			registry, err := remote.NewRegistry(host)
			if err != nil {
				return nil, fmt.Errorf("failed to create registry: %w", err)
			}
			registry.Client = client
			_ = registry.Ping(ctx) //nolint:errcheck // Pre-authentication is best effort; the registry operation reports connection failures.
		}
	}
	return client, nil
}

// ConfigureCredentials installs the provider or the default Docker store.
func ConfigureCredentials(client *auth.Client, provider ocicredentials.Provider, log *slog.Logger) error {
	if provider != nil {
		client.Credential = func(ctx context.Context, host string) (auth.Credential, error) {
			cred, err := provider(ctx, host)
			return auth.Credential{
				Username:     cred.Username,
				Password:     cred.Password,
				RefreshToken: cred.RefreshToken,
				AccessToken:  cred.AccessToken,
			}, err
		}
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

// AdaptCredentialFunc converts a legacy ORAS credential callback into a provider.
func AdaptCredentialFunc(fn auth.CredentialFunc) ocicredentials.Provider {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context, host string) (ocicredentials.Credential, error) {
		cred, err := fn(ctx, host)
		return ocicredentials.Credential{
			Username:     cred.Username,
			Password:     cred.Password,
			RefreshToken: cred.RefreshToken,
			AccessToken:  cred.AccessToken,
		}, err
	}
}
