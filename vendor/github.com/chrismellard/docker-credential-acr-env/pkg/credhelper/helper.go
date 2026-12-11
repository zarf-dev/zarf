// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package credhelper replaces github.com/chrismellard/docker-credential-acr-env in Zarf builds.
// Zarf never enables Cosign's Kubernetes keychain, the only consumer of this helper,
// so credential lookups always report credentials not found and no cloud SDK is linked.
package credhelper

import (
	"errors"

	"github.com/docker/docker-credential-helpers/credentials"
)

var errNotImplemented = errors.New("not implemented")

type ACRCredHelper struct{}

func NewACRCredentialsHelper() credentials.Helper {
	return &ACRCredHelper{}
}

func (ACRCredHelper) Get(string) (string, string, error) {
	return "", "", credentials.NewErrCredentialsNotFound()
}

func (ACRCredHelper) Add(*credentials.Credentials) error {
	return errNotImplemented
}

func (ACRCredHelper) Delete(string) error {
	return errNotImplemented
}

func (ACRCredHelper) List() (map[string]string, error) {
	return nil, errNotImplemented
}
