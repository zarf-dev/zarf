// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"fmt"
	"io"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/internal/pkgcfg"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
)

// FetchPackageDefinition fetches and parses the zarf.yaml layer of an already-fetched root manifest.
func FetchPackageDefinition(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher) (api.Package, error) {
	descriptor := spec.LocateLayer(root, layout.ZarfYAML)
	if spec.IsEmptyDescriptor(descriptor) {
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

// FetchPackageDefinition fetches and parses the remote package's zarf.yaml.
func (r *Remote) FetchPackageDefinition(ctx context.Context) (api.Package, error) {
	root, err := r.FetchRoot(ctx)
	if err != nil {
		return api.Package{}, err
	}
	return FetchPackageDefinition(ctx, root, r)
}

// FetchImagesIndex fetches the images/index.json file from the remote repository.
func (r *Remote) FetchImagesIndex(ctx context.Context) (*ocispec.Index, error) {
	manifest, err := r.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}
	result, err := oci.FetchJSONFile[*ocispec.Index](ctx, r, manifest, layout.IndexPath)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// FetchPackageFile returns a reader for a package file, assembling it from its chunk layers if it
// is stored in chunks. Reading returns an error if an assembled file does not match its digest.
func (r *Remote) FetchPackageFile(ctx context.Context, file layout.PackageFile) (io.ReadCloser, error) {
	if !file.Chunked() {
		if len(file.Layers) != 1 {
			return nil, fmt.Errorf("package file %q has %d layers, expected 1", file.Path, len(file.Layers))
		}
		return r.Fetch(ctx, file.Layers[0])
	}
	reader, writer := io.Pipe()
	go func() {
		writer.CloseWithError(layout.AssembleChunks(writer, file, func(chunk ocispec.Descriptor) (io.ReadCloser, error) {
			return r.Fetch(ctx, chunk)
		}))
	}()
	return reader, nil
}
