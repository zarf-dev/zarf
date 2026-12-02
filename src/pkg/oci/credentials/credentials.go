// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package credentials defines the credentials supplied to OCI registry clients.
package credentials

import "context"

// Credential contains the credentials for an OCI registry.
type Credential struct {
	Username string
	Password string
	// RefreshToken is exchanged for an access token during authentication.
	RefreshToken string
	// AccessToken is sent to the registry as a bearer token.
	AccessToken string
}

// Provider supplies credentials for a registry connection
// host, including its port if specified. Docker Hub uses registry-1.docker.io.
// Return a zero credential for anonymous access. A provider may be called concurrently.
type Provider func(ctx context.Context, host string) (Credential, error)
