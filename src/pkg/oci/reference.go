// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"strings"

	"github.com/opencontainers/go-digest"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
)

var (
	// ErrInvalidReference identifies a malformed OCI reference.
	ErrInvalidReference = ocitransport.ErrInvalidReference
	// ErrNotFound identifies content missing from an OCI repository or layout.
	ErrNotFound = ocitransport.ErrNotFound
)

// Reference identifies an OCI repository and optionally a tag or digest within it.
// A registry by itself can be used as a destination when publishing a package.
// FIXME: it'd be better if this matched the oras v3 api
type Reference struct {
	Registry   string
	Repository string
	Selector   string
}

// ParseReference parses a repository or artifact reference with an optional
// oci:// prefix. A digest takes precedence when a tag and digest are both given.
func ParseReference(value string) (Reference, error) {
	host, repository, selector, err := ocitransport.ParseReference(strings.TrimPrefix(value, helpers.OCIURLPrefix))
	return Reference{Registry: host, Repository: repository, Selector: selector}, err
}

// Validate checks that the reference identifies a repository or an artifact within it.
func (r Reference) Validate() error {
	return ocitransport.ValidateReference(r.Registry, r.Repository, r.Selector)
}

// ValidateRegistry checks the registry host, including for registry-only destinations.
func (r Reference) ValidateRegistry() error {
	return ocitransport.ValidateRegistry(r.Registry)
}

// Tag returns the tag selector, or an empty string for a repository or digest reference.
func (r Reference) Tag() string {
	if strings.Contains(r.Selector, ":") {
		return ""
	}
	return r.Selector
}

// String formats a reference without a scheme.
func (r Reference) String() string {
	if r.Repository == "" {
		return r.Registry
	}
	name := r.Registry + "/" + r.Repository
	if r.Selector == "" {
		return name
	}
	if _, err := digest.Parse(r.Selector); err == nil {
		return name + "@" + r.Selector
	}
	return name + ":" + r.Selector
}
