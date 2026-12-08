// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"fmt"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/internal/pkgcfg"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
)

// FetchPackageDefinition fetches and parses the zarf.yaml layer of an already-fetched root manifest.
func FetchPackageDefinition(ctx context.Context, root *ociv2.Manifest, fetcher content.Fetcher) (api.Package, error) {
	descriptor := root.Locate(layout.ZarfYAML)
	if ociv2.IsEmptyDescriptor(descriptor) {
		return api.Package{}, fmt.Errorf("unable to find %s in the manifest", layout.ZarfYAML)
	}
	b, err := content.FetchAll(ctx, fetcher, descriptor)
	if err != nil {
		return api.Package{}, err
	}
	defined, err := pkgcfg.ParseMultiDoc(ctx, b)
	if err != nil {
		return api.Package{}, err
	}
	return defined, nil
}

// FetchZarfYAML fetches the zarf.yaml file from the remote repository.
func (r *RemoteV2) FetchZarfYAML(ctx context.Context) (api.Package, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return api.Package{}, err
	}
	return FetchPackageDefinition(ctx, root, r)
}

// FetchImagesIndex fetches the images/index.json file from the remote repository.
func (r *RemoteV2) FetchImagesIndex(ctx context.Context) (*ocispec.Index, error) {
	manifest, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	result, err := ociv2.FetchJSONFile[*ocispec.Index](ctx, r, manifest, layout.IndexPath)
	if err != nil {
		return nil, err
	}
	return result, nil
}
