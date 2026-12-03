// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package images

import (
	"context"
	"fmt"
	"time"

	"github.com/zarf-dev/zarf/src/internal/cosignartifacts"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/types"
)

// CosignLookupOptions configures registry access for Cosign artifact discovery.
type CosignLookupOptions struct {
	types.RemoteOptions
	// CredentialProvider supplies registry credentials. A nil provider uses the Docker credential store.
	CredentialProvider credentials.Provider
}

// GetCosignArtifacts returns the signature and attestation references found for
// the given images, in input order, using one authenticated registry client.
func GetCosignArtifacts(ctx context.Context, imageRefs []string, opts CosignLookupOptions) ([]string, error) {
	hosts := make(map[string]struct{})
	normalizedRefs := make([]string, 0, len(imageRefs))
	for _, ref := range imageRefs {
		image, err := transform.ParseImageRef(ref)
		if err != nil {
			return nil, fmt.Errorf("could not parse image reference for cosign pre-auth %s: %w", ref, err)
		}
		hosts[image.Host] = struct{}{}
		normalizedRefs = append(normalizedRefs, image.Reference)
	}
	client, err := ocitransport.NewRegistryAuthClient(ctx, opts.InsecureSkipTLSVerify, 0, hosts, opts.CredentialProvider)
	if err != nil {
		return nil, err
	}
	if len(normalizedRefs) == 0 {
		return nil, nil
	}

	l := logger.From(ctx)
	start := time.Now()
	l.Info("looking up cosign artifacts for discovered images", "count", len(normalizedRefs))
	var artifacts []string
	for i, ref := range normalizedRefs {
		l.Debug("looking up cosign artifacts for image", "name", imageRefs[i])
		refs, err := cosignartifacts.Lookup(ctx, ref, client, opts.RemoteOptions)
		if err != nil {
			return nil, fmt.Errorf("could not lookup the cosign artifacts for image %s: %w", imageRefs[i], err)
		}
		artifacts = append(artifacts, refs...)
	}
	l.Debug("done looking up cosign artifacts for discovered images", "duration", time.Since(start))
	return artifacts, nil
}
