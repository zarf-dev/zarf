// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ociref parses and validates references to OCI registries and artifacts.
package ociref

import (
	_ "crypto/sha256" // Register SHA-256 with go-digest.
	_ "crypto/sha512" // Register SHA-384 and SHA-512 with go-digest.

	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

// Reference identifies an OCI registry, repository, or artifact. Tag and Digest
// may coexist, in which case the digest selects the artifact.
type Reference struct {
	Registry   string
	Repository string
	Tag        string
	Digest     string
}

// Parse parses a repository or artifact reference with an optional oci, http,
// or https scheme. It lowercases the registry and preserves the tag and digest.
func Parse(value string) (Reference, error) {
	ref, err := properties.NewReference(value)
	return Reference(ref), err
}

// Validate checks the registry, repository, and any tag or digest.
func (r Reference) Validate() error {
	return properties.Reference(r).Validate()
}

// ValidateRegistry checks the registry portion of the reference.
func (r Reference) ValidateRegistry() error {
	return properties.Reference(r).ValidateRegistry()
}

// Host returns the network host for the registry, including any port.
// For docker.io it returns registry-1.docker.io.
func (r Reference) Host() string {
	if r.Registry == "docker.io" {
		return "registry-1.docker.io"
	}
	return r.Registry
}

// GetReference returns the digest if set, otherwise the tag.
func (r Reference) GetReference() string {
	if r.Digest != "" {
		return r.Digest
	}
	return r.Tag
}

// String formats the reference without a scheme.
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
