// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ecr replaces github.com/awslabs/amazon-ecr-credential-helper/ecr-login in Zarf builds.
// Zarf never enables Cosign's Kubernetes keychain, the only consumer of this helper,
// so credential lookups always report credentials not found and no cloud SDK is linked.
package ecr

import (
	"errors"
	"io"

	"github.com/docker/docker-credential-helpers/credentials"
)

var errNotImplemented = errors.New("not implemented")

var _ credentials.Helper = (*ECRHelper)(nil)

type ECRHelper struct{}

type Option func(*ECRHelper)

func WithLogger(io.Writer) Option {
	return func(*ECRHelper) {}
}

func NewECRHelper(opts ...Option) *ECRHelper {
	helper := &ECRHelper{}
	for _, opt := range opts {
		opt(helper)
	}
	return helper
}

func (ECRHelper) Get(string) (string, string, error) {
	return "", "", credentials.NewErrCredentialsNotFound()
}

func (ECRHelper) Add(*credentials.Credentials) error {
	return errNotImplemented
}

func (ECRHelper) Delete(string) error {
	return errNotImplemented
}

func (ECRHelper) List() (map[string]string, error) {
	return nil, errNotImplemented
}
