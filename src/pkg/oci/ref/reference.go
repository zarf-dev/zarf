// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ref parses and validates references to OCI registries and artifacts.
package ref

import (
	_ "crypto/sha256" // Register SHA-256 with go-digest.
	_ "crypto/sha512" // Register SHA-384 and SHA-512 with go-digest.
	"fmt"
	"strings"

	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

// Reference identifies an OCI registry, repository, or artifact. Tag and digest
// may coexist, in which case the digest selects the artifact.
type Reference struct {
	value properties.Reference
}

// NewReference constructs a reference from its components. The registry is
// lowercased. A registry-only reference has an empty repository, tag and digest.
func NewReference(registry, repository, tag, digest string) (Reference, error) {
	value := properties.Reference{
		Registry:   strings.ToLower(registry),
		Repository: repository,
		Tag:        tag,
		Digest:     digest,
	}
	if repository == "" && tag == "" && digest == "" {
		if err := value.ValidateRegistry(); err != nil {
			return Reference{}, err
		}
	} else if err := value.Validate(); err != nil {
		return Reference{}, err
	}
	return Reference{value: value}, nil
}

// Parse parses a repository or artifact reference with an optional oci:// prefix.
// It lowercases the registry and preserves the tag and digest.
func Parse(value string) (Reference, error) {
	value, err := stripOCIScheme(value)
	if err != nil {
		return Reference{}, err
	}
	parsed, err := properties.NewReference(value)
	return Reference{value: parsed}, err
}

func stripOCIScheme(value string) (string, error) {
	value = strings.TrimPrefix(value, "oci://")
	if strings.Contains(value, "://") {
		return "", fmt.Errorf("%w: expected an address with an optional oci:// prefix", errdef.ErrInvalidReference)
	}
	return value, nil
}

// Registry returns the registry name, including any port.
func (r Reference) Registry() string {
	return r.value.Registry
}

// Repository returns the repository path.
func (r Reference) Repository() string {
	return r.value.Repository
}

// Tag returns the tag, if present.
func (r Reference) Tag() string {
	return r.value.Tag
}

// Digest returns the digest, if present.
func (r Reference) Digest() string {
	return r.value.Digest
}

// Validate checks that the reference addresses a repository or artifact.
func (r Reference) Validate() error {
	return r.value.Validate()
}

// ValidateRegistry checks the registry portion of the reference.
func (r Reference) ValidateRegistry() error {
	return r.value.ValidateRegistry()
}

// Host returns the network host for the registry, including any port.
// For docker.io it returns registry-1.docker.io.
func (r Reference) Host() string {
	return r.value.Host()
}

// GetReference returns the digest if set, otherwise the tag.
func (r Reference) GetReference() string {
	return r.value.GetReference()
}

// String formats the reference without a scheme.
func (r Reference) String() string {
	return r.value.String()
}
