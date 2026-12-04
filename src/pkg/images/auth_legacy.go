// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package images

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/zarf-dev/zarf/src/internal/ocihttp"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	orasRemote "oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// NewAuthClientFromDocker creates an ORAS auth client from the default Docker credentials store.
//
// Deprecated: As of Zarf v1.2.0, use [github.com/zarf-dev/zarf/src/pkg/ociv2.NewAuthClientFromDocker].
func NewAuthClientFromDocker(ctx context.Context, insecureSkipTLSVerify bool, responseHeaderTimeout time.Duration, preAuthHosts map[string]struct{}) (_ *auth.Client, err error) {
	credStore, err := credentials.NewStoreFromDocker(credentials.StoreOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get credentials: %w", err)
	}

	transport, err := ocihttp.NewTransport(insecureSkipTLSVerify, responseHeaderTimeout)
	if err != nil {
		return nil, err
	}

	client := &auth.Client{
		Client: &http.Client{
			Transport: retry.NewTransport(transport),
		},
		Cache:      auth.NewCache(),
		Credential: credentials.Credential(credStore),
	}

	logger.From(ctx).Debug("gathering credentials from default Docker config file", "credentialsConfigured", credStore.IsAuthConfigured())

	// We ping registries to pre-authenticate as some auth mechanisms open up a browser.
	// When this happens concurrently a browser tab is opened for each image from that host and authenticating to one tab will not propagate creds.
	// Instead we auth synchronously with ping so the auth is cached before concurrent fetch.
	if credStore.IsAuthConfigured() {
		for host := range preAuthHosts {
			if host == "" {
				continue
			}
			registry, err := orasRemote.NewRegistry(host)
			if err != nil {
				return nil, fmt.Errorf("failed to create registry: %w", err)
			}
			registry.Client = client
			_ = registry.Ping(ctx) //nolint: errcheck
		}
	}

	return client, nil
}
