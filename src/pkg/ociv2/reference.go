// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import "github.com/oras-project/oras-go/v3/registry/remote/properties"

// Reference identifies an OCI registry, repository, or artifact. A registry
// alone can be used as a publishing destination. Tag and Digest may coexist,
// in which case the digest selects the artifact.
type Reference struct {
	Registry   string
	Repository string
	Tag        string
	Digest     string
}

// ParseReference parses a repository or artifact reference with an optional
// oci, http, or https scheme.
func ParseReference(value string) (Reference, error) {
	ref, err := properties.NewReference(value)
	if err != nil {
		return Reference{}, err
	}
	return Reference{Registry: ref.Registry, Repository: ref.Repository, Tag: ref.Tag, Digest: ref.Digest}, nil
}

// Validate checks the registry, repository, and any tag or digest.
func (r Reference) Validate() error {
	return r.orasReference().Validate()
}

// ValidateRegistry checks the registry portion of the reference.
func (r Reference) ValidateRegistry() error {
	return r.orasReference().ValidateRegistry()
}

// Host returns the network host for the registry, including any port.
func (r Reference) Host() string {
	return r.orasReference().Host()
}

// GetReference returns the digest if set, otherwise the tag.
func (r Reference) GetReference() string {
	return r.orasReference().GetReference()
}

// String formats the reference without a scheme.
func (r Reference) String() string {
	return r.orasReference().String()
}

func (r Reference) orasReference() properties.Reference {
	return properties.Reference{Registry: r.Registry, Repository: r.Repository, Tag: r.Tag, Digest: r.Digest}
}
