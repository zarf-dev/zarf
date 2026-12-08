// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// NewAuthClientFromDocker creates an ORAS auth client from the default Docker
// credentials store and optionally primes authentication for preAuthHosts.
func NewAuthClientFromDocker(ctx context.Context, insecureSkipTLSVerify bool, responseHeaderTimeout time.Duration, preAuthHosts map[string]struct{}) (*auth.Client, error) {
	credStore, err := credentials.NewStoreFromDocker(credentials.StoreOptions{IgnoreDefaultNativeStore: true})
	if err != nil {
		return nil, fmt.Errorf("failed to get credentials: %w", err)
	}

	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("could not get default transport")
	}
	transport = transport.Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: insecureSkipTLSVerify}
	transport.ResponseHeaderTimeout = responseHeaderTimeout

	client := &auth.Client{
		Client:         &http.Client{Transport: retry.NewTransport(transport)},
		Cache:          auth.NewCache(),
		CredentialFunc: remote.NewCredentialFunc(credStore),
	}
	client.TokenFetcher = auth.NewCompositeTokenFetcher(client.Client, client.Header, client.ClientID, true)

	logger.From(ctx).Debug("gathering credentials from default Docker config file", "credentialsConfigured", credStore.IsAuthConfigured())

	// Ping serially so interactive credential helpers can complete before concurrent repository requests.
	if len(preAuthHosts) > 0 && credStore.IsAuthConfigured() {
		for host := range preAuthHosts {
			if host == "" {
				continue
			}
			registry, err := remote.NewRegistry(host)
			if err != nil {
				return nil, fmt.Errorf("failed to create registry: %w", err)
			}
			registry.Client = client
			_ = registry.Ping(ctx) //nolint:errcheck // Authentication can fall back to the first registry request.
		}
	}

	return client, nil
}
