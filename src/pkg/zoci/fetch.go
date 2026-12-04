// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"fmt"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/internal/pkgcfg"
	"github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // The legacy package read APIs use oci.Manifest.
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"oras.land/oras-go/v2/content"
)

// FetchZarfYAML fetches and parses the zarf.yaml layer of an already-fetched root manifest.
//
// Deprecated: Use [FetchPackageDefinition].
func FetchZarfYAML(ctx context.Context, root *oci.Manifest, fetcher content.Fetcher) (api.Package, error) {
	return FetchPackageDefinition(ctx, &root.Manifest, fetcher)
}

// FetchPackageDefinition fetches, verifies, and parses the zarf.yaml layer in root.
func FetchPackageDefinition(ctx context.Context, root *ocispec.Manifest, fetcher ociv2.Fetcher) (api.Package, error) {
	descriptor := ocipackage.LocateLayer(root, layout.ZarfYAML)
	if emptyDescriptor(descriptor) {
		return api.Package{}, fmt.Errorf("unable to find %s in the manifest", layout.ZarfYAML)
	}
	b, err := ocitransport.ReadContent(ctx, fetcher, descriptor)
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
//
// Deprecated: Use [PackageRemote.FetchPackageDefinition].
func (r *Remote) FetchZarfYAML(ctx context.Context) (api.Package, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return api.Package{}, err
	}
	return FetchPackageDefinition(ctx, &root.Manifest, r)
}

// FetchImagesIndex fetches the images/index.json file from the remote repository.
//
// Deprecated: Fetch the package manifest and its image index layer with [PackageRemote].
func (r *Remote) FetchImagesIndex(ctx context.Context) (*ocispec.Index, error) {
	manifest, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	return fetchLayerJSON[*ocispec.Index](ctx, r, &manifest.Manifest, layout.IndexPath)
}

func fetchLayerJSON[T any](ctx context.Context, fetcher ociv2.Fetcher, manifest *ocispec.Manifest, path string) (result T, err error) {
	if desc := ocipackage.LocateLayer(manifest, path); !emptyDescriptor(desc) {
		return ocitransport.FetchJSON[T](ctx, fetcher, desc)
	}
	return result, fmt.Errorf("unable to find %s in the manifest", path)
}

func emptyDescriptor(desc ocispec.Descriptor) bool {
	return desc.Digest == "" && desc.Size == 0
}
