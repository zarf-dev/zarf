// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"context"
	"fmt"
	"log/slog"

	ocicredentials "github.com/zarf-dev/zarf/src/pkg/oci/credentials"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
)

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
