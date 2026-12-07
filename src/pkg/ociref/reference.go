// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ociref parses and validates references to OCI registries and artifacts.
package ociref

import (
	_ "crypto/sha256" // Register SHA-256 with go-digest.
	_ "crypto/sha512" // Register SHA-384 and SHA-512 with go-digest.
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/opencontainers/go-digest"
)

// ErrInvalidReference indicates that an OCI reference is malformed.
var ErrInvalidReference = errors.New("invalid reference")

var (
	repositoryPattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	tagPattern        = regexp.MustCompile(`^[\w][\w.-]{0,127}$`)
)

// Reference identifies an OCI registry, repository, or artifact. A registry
// alone can be used as a publishing destination. Tag and Digest may coexist,
// in which case the digest selects the artifact.
type Reference struct {
	Registry   string
	Repository string
	Tag        string
	Digest     string
}

// Parse parses a repository or artifact reference with an optional oci, http,
// or https scheme. It lowercases the registry and preserves the tag and digest.
func Parse(value string) (Reference, error) {
	registry, path, _ := strings.Cut(trimScheme(value), "/")
	if path == "" {
		return Reference{}, fmt.Errorf("%w: missing registry or repository", ErrInvalidReference)
	}
	repositoryAndTag, digestValue, hasDigest := strings.Cut(path, "@")
	if hasDigest && digestValue == "" {
		return Reference{}, fmt.Errorf("%w: missing digest", ErrInvalidReference)
	}
	repository, tag, hasTag := strings.Cut(repositoryAndTag, ":")
	if hasTag && tag == "" && !hasDigest {
		return Reference{}, fmt.Errorf("%w: missing tag", ErrInvalidReference)
	}
	ref := Reference{Registry: strings.ToLower(registry), Repository: repository, Tag: tag, Digest: digestValue}
	if err := ref.Validate(); err != nil {
		return Reference{}, err
	}
	return ref, nil
}

// ParseNamespace parses a registry with an optional namespace path and scheme.
// It lowercases the registry and accepts a single trailing slash. A namespace
// cannot include a tag or digest.
func ParseNamespace(value string) (Reference, error) {
	registry, repository, _ := strings.Cut(trimScheme(value), "/")
	ref := Reference{Registry: strings.ToLower(registry), Repository: repository}
	if err := ref.ValidateNamespace(); err != nil {
		return Reference{}, err
	}
	ref.Repository = strings.TrimSuffix(ref.Repository, "/")
	return ref, nil
}

func trimScheme(value string) string {
	for _, prefix := range []string{"oci://", "http://", "https://"} {
		value = strings.TrimPrefix(value, prefix)
	}
	return value
}

// Validate checks the registry, repository, and any tag or digest.
func (r Reference) Validate() error {
	if err := r.ValidateRegistry(); err != nil {
		return err
	}
	if err := validateRepository(r.Repository); err != nil {
		return err
	}
	if r.Digest != "" {
		if _, err := digest.Parse(r.Digest); err != nil {
			return fmt.Errorf("%w: invalid digest %q: %w", ErrInvalidReference, r.Digest, err)
		}
	}
	if r.Tag != "" && !tagPattern.MatchString(r.Tag) {
		return fmt.Errorf("%w: invalid tag %q", ErrInvalidReference, r.Tag)
	}
	return nil
}

// ValidateNamespace checks a registry and optional namespace path. It allows a
// single trailing slash in the path and rejects a tag or digest.
func (r Reference) ValidateNamespace() error {
	if err := r.ValidateRegistry(); err != nil {
		return err
	}
	if r.Tag != "" || r.Digest != "" || strings.ContainsAny(r.Repository, ":@") {
		return fmt.Errorf("%w: namespace must not include a tag or digest", ErrInvalidReference)
	}
	if r.Repository == "" {
		return nil
	}
	return validateRepository(strings.TrimSuffix(r.Repository, "/"))
}

func validateRepository(repository string) error {
	if !repositoryPattern.MatchString(repository) {
		return fmt.Errorf("%w: invalid repository %q", ErrInvalidReference, repository)
	}
	return nil
}

// ValidateRegistry checks the registry portion of the reference.
func (r Reference) ValidateRegistry() error {
	uri, err := url.ParseRequestURI("oci://" + r.Registry)
	if err != nil || uri.Host == "" || uri.Host != r.Registry {
		return fmt.Errorf("%w: invalid registry %q", ErrInvalidReference, r.Registry)
	}
	if strings.Contains(uri.Hostname(), ":") && !strings.HasPrefix(r.Registry, "[") {
		return fmt.Errorf("%w: invalid registry %q", ErrInvalidReference, r.Registry)
	}
	return nil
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
