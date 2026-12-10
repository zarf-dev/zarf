// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package component

import (
	"context"
	"fmt"

	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"oras.land/oras-go/v2/registry"
)

// Publish publishes a component to a registry namespace.
//
// Deprecated: Use [PublishToRegistry] with ref.Namespace.
//
// TODO: remove after v1.5.0
func Publish(ctx context.Context, componentPath string, destination registry.Reference, opts PublishOptions) (registry.Reference, error) {
	// Legacy component publishing used only the registry and repository fields.
	namespace, err := ref.NewNamespace(destination.Registry, destination.Repository)
	if err != nil {
		return registry.Reference{}, ocicompat.WithLegacyErrors(fmt.Errorf("invalid publishing destination: %w", err))
	}
	published, err := PublishToRegistry(ctx, componentPath, namespace, opts)
	return ocicompat.ToLegacy(published), ocicompat.WithLegacyErrors(err)
}
