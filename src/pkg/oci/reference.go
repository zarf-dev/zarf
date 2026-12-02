// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"strings"

	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
)

var (
	// ErrInvalidReference identifies a malformed OCI reference.
	ErrInvalidReference = ocitransport.ErrInvalidReference
	// ErrNotFound identifies content missing from an OCI repository or layout.
	ErrNotFound = ocitransport.ErrNotFound
	// ErrPlatformNotFound identifies an artifact without a manifest for the requested
	// platform. The returned error also matches ErrNotFound.
	ErrPlatformNotFound = ocitransport.ErrPlatformNotFound
)

// Reference identifies an OCI repository and optionally a tag and digest within it.
// A registry by itself can be used as a destination when publishing a package.
type Reference struct {
	Registry   string
	Repository string
	Tag        string
	Digest     string
}

// ParseReference parses a repository or artifact reference with an optional OCI
// or HTTP scheme. It retains both the tag and digest when present.
func ParseReference(value string) (Reference, error) {
	value = strings.TrimPrefix(value, helpers.OCIURLPrefix)
	value = strings.TrimPrefix(value, "http://")
	value = strings.TrimPrefix(value, "https://")
	host, repository, tag, digest, err := ocitransport.ParseReference(value)
	return Reference{Registry: host, Repository: repository, Tag: tag, Digest: digest}, err
}

// Validate checks that the reference identifies a repository or an artifact within it.
func (r Reference) Validate() error {
	return ocitransport.ValidateReference(r.Registry, r.Repository, r.Tag, r.Digest)
}

// ValidateRegistry checks the registry host, including for registry-only destinations.
func (r Reference) ValidateRegistry() error {
	return ocitransport.ValidateRegistry(r.Registry)
}

// GetReference returns the digest if present, or the tag otherwise.
func (r Reference) GetReference() string {
	if r.Digest != "" {
		return r.Digest
	}
	return r.Tag
}

// String formats a reference without a scheme.
func (r Reference) String() string {
	if r.Repository == "" {
		return r.Registry
	}
	ref := r.Registry + "/" + r.Repository
	if r.Tag != "" {
		ref += ":" + r.Tag
	}
	if r.Digest != "" {
		ref += "@" + r.Digest
	}
	return ref
}
