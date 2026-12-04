// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ocitransport implements registry and content operations using ORAS.
package ocitransport

import (
	"errors"
	"fmt"
	"strings"

	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
)

var (
	// ErrInvalidReference identifies a malformed OCI reference.
	ErrInvalidReference = errors.New("invalid reference")
	// ErrNotFound identifies content missing from an OCI repository or layout.
	ErrNotFound = errors.New("not found")
	// ErrPlatformNotFound identifies an artifact without a manifest for the requested platform.
	ErrPlatformNotFound = errors.New("platform not found")
)

// classifiedError preserves the error chain for existing ORAS v2 callers while
// also exposing a category that is independent of the backend.
type classifiedError struct {
	category error
	cause    error
}

func (e classifiedError) Error() string        { return e.cause.Error() }
func (e classifiedError) Unwrap() error        { return e.cause }
func (e classifiedError) Is(target error) bool { return e.category == target }

// ClassifyError adds a Zarf error category while preserving the backend error.
func ClassifyError(err error) error {
	switch {
	case errors.Is(err, errdef.ErrInvalidReference) && !errors.Is(err, ErrInvalidReference):
		return classifiedError{category: ErrInvalidReference, cause: err}
	case errors.Is(err, errdef.ErrNotFound) && !errors.Is(err, ErrNotFound):
		return classifiedError{category: ErrNotFound, cause: err}
	default:
		return err
	}
}

// MissingContent returns a not-found error for a local OCI content source.
func MissingContent() error {
	return ClassifyError(errdef.ErrNotFound)
}

// ParseReference extracts the parts of an OCI reference, keeping both selectors.
func ParseReference(value string) (host, repository, tag, digest string, err error) {
	host, path, _ := strings.Cut(value, "/")
	if path == "" {
		return "", "", "", "", ClassifyError(fmt.Errorf("%w: missing registry or repository", errdef.ErrInvalidReference))
	}
	name, digest, hasDigest := strings.Cut(path, "@")
	if hasDigest && digest == "" {
		return "", "", "", "", ClassifyError(fmt.Errorf("%w: missing digest", errdef.ErrInvalidReference))
	}
	repository, tag, hasTag := strings.Cut(name, ":")
	if hasTag && tag == "" && !hasDigest {
		return "", "", "", "", ClassifyError(fmt.Errorf("%w: missing tag", errdef.ErrInvalidReference))
	}
	host = strings.ToLower(host)
	if err := ValidateReference(host, repository, tag, digest); err != nil {
		return "", "", "", "", err
	}
	return host, repository, tag, digest, nil
}

// ValidateReference validates the parts of an artifact reference.
func ValidateReference(host, repository, tag, digest string) error {
	ref := registry.Reference{Registry: host, Repository: repository}
	if err := ref.Validate(); err != nil {
		return ClassifyError(err)
	}
	if digest != "" {
		ref.Reference = digest
		if err := ref.ValidateReferenceAsDigest(); err != nil {
			return ClassifyError(err)
		}
	}
	if tag != "" {
		return ValidateTag(tag)
	}
	return nil
}

// ValidateTag checks that tag is a nonempty OCI tag.
func ValidateTag(tag string) error {
	return ClassifyError(registry.Reference{Reference: tag}.ValidateReferenceAsTag())
}

// SplitLegacySelector separates the single selector stored by an ORAS v2 reference.
func SplitLegacySelector(selector string) (tag, digest string) {
	if strings.Contains(selector, ":") {
		return "", selector
	}
	return selector, ""
}

// ValidateRegistry validates an OCI registry host.
func ValidateRegistry(host string) error {
	return ClassifyError(registry.Reference{Registry: host}.ValidateRegistry())
}
