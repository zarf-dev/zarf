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
// Each priming ping has a two-second deadline and allows one retry per HTTP
// request, with the wait capped at 250 milliseconds.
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

	cache := auth.NewCache()
	credentialFunc := remote.NewCredentialFunc(credStore)
	newClient := func(rt *retry.Transport) *auth.Client {
		client := &auth.Client{
			Client:         &http.Client{Transport: rt},
			Cache:          cache,
			CredentialFunc: credentialFunc,
		}
		client.TokenFetcher = auth.NewCompositeTokenFetcher(client.Client, client.Header, client.ClientID, true)
		return client
	}
	client := newClient(retry.NewTransport(transport))

	logger.From(ctx).Debug("gathering credentials from default Docker config file", "credentialsConfigured", credStore.IsAuthConfigured())

	// We ping registries to pre-authenticate as some auth mechanisms open up a browser.
	// When this happens concurrently a browser tab is opened for each image from that host and authenticating to one tab will not propagate creds.
	// Instead we auth synchronously with ping so the auth is cached before concurrent fetch.
	if len(preAuthHosts) > 0 && credStore.IsAuthConfigured() {
		pingClient := newClient(&retry.Transport{Base: transport, Policy: preAuthRetryPolicy})
		for host := range preAuthHosts {
			if host == "" {
				continue
			}
			registry, err := remote.NewRegistry(host)
			if err != nil {
				return nil, fmt.Errorf("failed to create registry: %w", err)
			}
			registry.Client = pingClient
			pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = registry.Ping(pingCtx) //nolint:errcheck // Authentication can fall back to the first registry request.
			cancel()
		}
	}

	return client, nil
}

func preAuthRetryPolicy() retry.Policy {
	return &retry.GenericPolicy{
		Retryable: retry.DefaultPredicate,
		Backoff:   retry.DefaultBackoff,
		MaxWait:   250 * time.Millisecond,
		MaxRetry:  1,
	}
}
