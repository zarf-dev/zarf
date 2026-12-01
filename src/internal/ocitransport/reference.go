// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ocitransport implements registry and content operations using ORAS.
package ocitransport

import (
	"errors"

	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
)

var (
	// ErrInvalidReference identifies a malformed OCI reference.
	ErrInvalidReference = errors.New("invalid reference")
	// ErrNotFound identifies content missing from an OCI repository or layout.
	ErrNotFound = errors.New("not found")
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

func classifyError(err error) error {
	switch {
	case errors.Is(err, errdef.ErrInvalidReference):
		return classifiedError{category: ErrInvalidReference, cause: err}
	case errors.Is(err, errdef.ErrNotFound):
		return classifiedError{category: ErrNotFound, cause: err}
	default:
		return err
	}
}

// MissingContent returns a not-found error for a local OCI content source.
func MissingContent() error {
	return classifyError(errdef.ErrNotFound)
}

// ParseReference returns the registry, repository, and selector of an OCI reference.
func ParseReference(value string) (host, repository, selector string, err error) {
	ref, err := registry.ParseReference(value)
	return ref.Registry, ref.Repository, ref.Reference, classifyError(err)
}

// ValidateReference validates the parts of an artifact reference.
func ValidateReference(host, repository, selector string) error {
	ref := registry.Reference{Registry: host, Repository: repository, Reference: selector}
	return classifyError(ref.Validate())
}

// ValidateRegistry validates an OCI registry host.
func ValidateRegistry(host string) error {
	return classifyError(registry.Reference{Registry: host}.ValidateRegistry())
}
