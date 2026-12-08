// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package component

import (
	"context"

	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"oras.land/oras-go/v2/registry"
)

// Publish publishes a component to a registry namespace.
//
// Deprecated: Use [PublishTo] with ociref.Namespace.
func Publish(ctx context.Context, componentPath string, destination registry.Reference, opts PublishOptions) (registry.Reference, error) {
	// Legacy component publishing used only the registry and repository fields.
	namespace := ociref.Namespace{Registry: destination.Registry, Path: destination.Repository}
	ref, err := PublishTo(ctx, componentPath, namespace, opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}
