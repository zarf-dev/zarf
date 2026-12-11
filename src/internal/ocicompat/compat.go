// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ocicompat bridges the ORAS v2 types exposed by Zarf's legacy SDK.
package ocicompat

import (
	"errors"
	"fmt"
	"strings"

	newerr "github.com/oras-project/oras-go/v3/errdef"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	olderr "oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
)

// FromLegacy converts an ORAS v2 registry reference.
func FromLegacy(legacy registry.Reference) (ref.Reference, error) {
	if strings.Contains(legacy.Reference, ":") {
		return ref.NewReference(legacy.Registry, legacy.Repository, "", legacy.Reference)
	}
	return ref.NewReference(legacy.Registry, legacy.Repository, legacy.Reference, "")
}

// NamespaceFromLegacy converts an ORAS v2 package publishing destination.
// A registry-only destination ignores the selector, as in registry.Reference.String.
func NamespaceFromLegacy(legacy registry.Reference) (ref.Namespace, error) {
	if legacy.Repository != "" && legacy.Reference != "" {
		return ref.Namespace{}, fmt.Errorf("%w: namespace must not include a tag or digest", newerr.ErrInvalidReference)
	}
	namespace, err := ref.NewNamespace(legacy.Registry, legacy.Repository)
	if err != nil {
		return ref.Namespace{}, fmt.Errorf("invalid publishing destination: %w", err)
	}
	return namespace, nil
}

// ToLegacy converts a Zarf reference to the ORAS v2 reference format.
func ToLegacy(ref ref.Reference) registry.Reference {
	return registry.Reference{Registry: ref.Registry(), Repository: ref.Repository(), Reference: ref.GetReference()}
}

// WithLegacyErrors lets errors from ORAS v3 match their original ORAS v2 sentinels.
func WithLegacyErrors(err error) error {
	if err == nil {
		return nil
	}
	return legacyError{err}
}

type legacyError struct{ error }

func (e legacyError) Unwrap() error { return e.error }

func (e legacyError) Is(target error) bool {
	switch target {
	case olderr.ErrAlreadyExists:
		return errors.Is(e.error, newerr.ErrAlreadyExists)
	case olderr.ErrInvalidDigest:
		return errors.Is(e.error, newerr.ErrInvalidDigest)
	case olderr.ErrInvalidReference:
		return errors.Is(e.error, newerr.ErrInvalidReference)
	case olderr.ErrInvalidMediaType:
		return errors.Is(e.error, newerr.ErrInvalidMediaType)
	case olderr.ErrMissingReference:
		return errors.Is(e.error, newerr.ErrMissingReference)
	case olderr.ErrNotFound:
		return errors.Is(e.error, newerr.ErrNotFound)
	case olderr.ErrSizeExceedsLimit:
		return errors.Is(e.error, newerr.ErrSizeExceedsLimit)
	case olderr.ErrTooManyPages:
		return errors.Is(e.error, newerr.ErrTooManyPages)
	case olderr.ErrUnsupported:
		return errors.Is(e.error, newerr.ErrUnsupported)
	case olderr.ErrUnsupportedVersion:
		return errors.Is(e.error, newerr.ErrUnsupportedVersion)
	}
	return false
}
