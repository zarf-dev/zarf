// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package credhelper replaces github.com/mozillazg/docker-credential-acr-helper in Zarf builds.
// Zarf never enables Cosign's Kubernetes keychain, the only consumer of this helper,
// so credential lookups always report credentials not found and no cloud SDK is linked.
package credhelper

import (
	"errors"
	"io"

	"github.com/docker/docker-credential-helpers/credentials"
)

var errNotImplemented = errors.New("not implemented")

var _ credentials.Helper = (*ACRHelper)(nil)

type ACRHelper struct{}

func NewACRHelper() *ACRHelper {
	return &ACRHelper{}
}

func (a *ACRHelper) WithLoggerOut(io.Writer) *ACRHelper {
	return a
}

func (*ACRHelper) Get(string) (string, string, error) {
	return "", "", credentials.NewErrCredentialsNotFound()
}

func (*ACRHelper) Add(*credentials.Credentials) error {
	return errNotImplemented
}

func (*ACRHelper) Delete(string) error {
	return errNotImplemented
}

func (*ACRHelper) List() (map[string]string, error) {
	return nil, errNotImplemented
}
