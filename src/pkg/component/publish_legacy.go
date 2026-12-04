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
// Deprecated: As of Zarf v1.2.0, use [PublishToReference] with ociref.Reference.
// FIXME: don't add the eligible for removal notes
// This function is eligible for removal starting in Zarf v1.6.0.
func Publish(ctx context.Context, componentPath string, destination registry.Reference, opts PublishOptions) (registry.Reference, error) {
	ref, err := PublishToReference(ctx, componentPath, ocicompat.FromLegacy(destination), opts)
	return ocicompat.ToLegacy(ref), ocicompat.WithLegacyErrors(err)
}
