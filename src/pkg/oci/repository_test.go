// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestRepositoryPublishesIndex(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	host := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo, err := oci.NewRepository(ctx, host, "components", oci.RepositoryOptions{AllowPlainHTTP: true})
	require.NoError(t, err)

	config := []byte(`{}`)
	layer := []byte("component resource")
	manifest := ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageManifest,
		Config: ocispec.Descriptor{
			MediaType: ocispec.MediaTypeEmptyJSON,
			Digest:    digest.FromBytes(config),
			Size:      int64(len(config)),
		},
		Layers: []ocispec.Descriptor{{
			MediaType: "application/vnd.example.component.layer.v1",
			Digest:    digest.FromBytes(layer),
			Size:      int64(len(layer)),
		}},
	}
	manifestBytes, err := json.Marshal(manifest)
	require.NoError(t, err)
	root := ocispec.Descriptor{
		MediaType: manifest.MediaType,
		Digest:    digest.FromBytes(manifestBytes),
		Size:      int64(len(manifestBytes)),
	}
	source := repositoryContent{
		manifest.Config.Digest:    config,
		manifest.Layers[0].Digest: layer,
		root.Digest:               manifestBytes,
	}
	require.NoError(t, repo.PushGraph(ctx, source, root, oci.PushGraphOptions{}))
	resolved, err := repo.Resolve(ctx, root.Digest.String())
	require.NoError(t, err)
	require.Equal(t, root, resolved)

	root.Platform = &ocispec.Platform{Architecture: "amd64"}
	index, err := repo.PushUpdatedIndex(ctx, "release", root)
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, index.MediaType)
	resolved, err = repo.Resolve(ctx, index.Digest.String())
	require.NoError(t, err)
	require.Equal(t, index, resolved)
	_, err = repo.Resolve(ctx, "release")
	require.ErrorIs(t, err, oci.ErrNotFound)

	require.NoError(t, repo.Tag(ctx, index, "release"))
	resolved, err = repo.Resolve(ctx, "release")
	require.NoError(t, err)
	require.Equal(t, index, resolved)
}

type repositoryContent map[digest.Digest][]byte

func (s repositoryContent) Fetch(_ context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	data, ok := s[desc.Digest]
	if !ok {
		return nil, oci.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s repositoryContent) Exists(_ context.Context, desc ocispec.Descriptor) (bool, error) {
	_, ok := s[desc.Digest]
	return ok, nil
}
