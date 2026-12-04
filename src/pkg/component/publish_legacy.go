// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package component

import (
	"context"

	"github.com/zarf-dev/zarf/src/internal/ocicompat"
	"oras.land/oras-go/v2/registry"
)

// Publish publishes a component to a registry namespace.
//
// Deprecated: As of Zarf v1.2.0, use [PublishTo] with ociref.Reference.
func Publish(ctx context.Context, componentPath string, destination registry.Reference, opts PublishOptions) (registry.Reference, error) {
	ref, err := PublishTo(ctx, componentPath, ocicompat.FromLegacy(destination), opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}
