// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ocipackage handles the OCI representation of Zarf packages.
package ocipackage

import (
	"context"
	"encoding/json"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
)

// UpdateIndex sets the package manifest for platform and publishes the index under tag.
func UpdateIndex(ctx context.Context, repo *ocitransport.Repository, tag string, platform *ocispec.Platform, published ocispec.Descriptor) error {
	var index ocispec.Index
	exists, err := repo.ManifestExists(ctx, tag)
	if err != nil {
		return err
	}
	if exists {
		data, err := repo.FetchManifest(ctx, tag)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &index); err != nil {
			return err
		}
	} else {
		index = ocispec.Index{
			MediaType: ocispec.MediaTypeImageIndex,
			Versioned: specs.Versioned{SchemaVersion: 2},
		}
	}

	updated := false
	for i := range index.Manifests {
		manifest := &index.Manifests[i]
		if manifest.Platform != nil && manifest.Platform.Architecture == platform.Architecture {
			manifest.Digest = published.Digest
			manifest.Size = published.Size
			manifest.Platform = platform
			updated = true
			break
		}
	}
	if !updated {
		index.Manifests = append(index.Manifests, ocispec.Descriptor{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    published.Digest,
			Size:      published.Size,
			Platform:  platform,
		})
	}

	data, err := json.Marshal(index)
	if err != nil {
		return err
	}
	_, err = repo.PushManifest(ctx, tag, ocispec.MediaTypeImageIndex, data)
	return err
}
