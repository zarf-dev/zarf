// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociref

import (
	"fmt"
	"strings"

	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

// Namespace is the registry and optional path under which an artifact is published.
type Namespace struct {
	Registry string
	// Path is empty for the root namespace.
	Path string
}

// ParseNamespace parses a registry with an optional namespace path and scheme.
// It lowercases the registry and removes a single trailing slash.
func ParseNamespace(value string) (Namespace, error) {
	for _, prefix := range []string{"oci://", "http://", "https://"} {
		value = strings.TrimPrefix(value, prefix)
	}
	registry, path, _ := strings.Cut(value, "/")
	namespace := Namespace{Registry: strings.ToLower(registry), Path: path}
	if err := namespace.Validate(); err != nil {
		return Namespace{}, err
	}
	namespace.Path = strings.TrimSuffix(namespace.Path, "/")
	return namespace, nil
}

// Validate checks the registry and optional path. It allows a single trailing
// slash in the path and rejects a tag or digest.
func (n Namespace) Validate() error {
	ref := properties.Reference{Registry: n.Registry, Repository: strings.TrimSuffix(n.Path, "/")}
	if err := ref.ValidateRegistry(); err != nil {
		return err
	}
	if strings.ContainsAny(n.Path, ":@") {
		return fmt.Errorf("%w: namespace must not include a tag or digest", errdef.ErrInvalidReference)
	}
	if n.Path == "" {
		return nil
	}
	return ref.ValidateRepository()
}

// String formats the namespace without a scheme or trailing slash.
func (n Namespace) String() string {
	if n.Path == "" {
		return n.Registry
	}
	return n.Registry + "/" + strings.TrimSuffix(n.Path, "/")
}
