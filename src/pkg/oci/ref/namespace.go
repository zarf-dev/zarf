// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ref

import (
	"fmt"
	"strings"

	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

// Namespace is the registry and optional path under which an artifact is published.
type Namespace struct {
	registry string
	path     string
}

// NewNamespace constructs a namespace from a registry and optional path.
// It lowercases the registry and removes a single trailing slash from the path.
func NewNamespace(registry, path string) (Namespace, error) {
	namespace := Namespace{registry: strings.ToLower(registry), path: path}
	if err := namespace.Validate(); err != nil {
		return Namespace{}, err
	}
	namespace.path = strings.TrimSuffix(namespace.path, "/")
	return namespace, nil
}

// ParseNamespace parses a registry with an optional namespace path and scheme.
// It lowercases the registry and removes a single trailing slash.
func ParseNamespace(value string) (Namespace, error) {
	for _, prefix := range []string{"oci://", "http://", "https://"} {
		value = strings.TrimPrefix(value, prefix)
	}
	registry, path, _ := strings.Cut(value, "/")
	return NewNamespace(registry, path)
}

// Registry returns the registry name, including any port.
func (n Namespace) Registry() string {
	return n.registry
}

// Path returns the namespace path. It is empty for the root namespace.
func (n Namespace) Path() string {
	return n.path
}

// Validate checks the registry and optional path. It allows a single trailing
// slash in the path and rejects a tag or digest.
func (n Namespace) Validate() error {
	ref := properties.Reference{Registry: n.registry, Repository: strings.TrimSuffix(n.path, "/")}
	if err := ref.ValidateRegistry(); err != nil {
		return err
	}
	if strings.ContainsAny(n.path, ":@") {
		return fmt.Errorf("%w: namespace must not include a tag or digest", errdef.ErrInvalidReference)
	}
	if n.path == "" {
		return nil
	}
	return ref.ValidateRepository()
}

// String formats the namespace without a scheme or trailing slash.
func (n Namespace) String() string {
	if n.path == "" {
		return n.registry
	}
	return n.registry + "/" + n.path
}
