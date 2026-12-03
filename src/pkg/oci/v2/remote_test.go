// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestRemotePublishesIndex(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	host := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	remote, err := oci.NewRemote(ctx, host, "components", oci.RemoteOptions{AllowPlainHTTP: true})
	require.NoError(t, err)

	linux := pushManifest(ctx, t, remote, "linux", ocispec.Platform{OS: "linux", Architecture: "amd64"})
	windows := pushManifest(ctx, t, remote, "windows", ocispec.Platform{OS: "windows", Architecture: "amd64"})
	index, err := remote.PushIndex(ctx, ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{linux, windows},
	})
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, index.MediaType)
	requireIndex(ctx, t, remote, index, linux, windows)
	_, err = remote.Resolve(ctx, "release")
	require.ErrorIs(t, err, oci.ErrNotFound)
	require.NoError(t, remote.Tag(ctx, index, "release"))
	resolved, err := remote.Resolve(ctx, "release")
	require.NoError(t, err)
	require.Equal(t, index, resolved)

	selected, err := remote.ResolvePlatform(ctx, "release", *windows.Platform)
	require.NoError(t, err)
	require.Equal(t, windows, selected)
	_, err = remote.ResolvePlatform(ctx, "release", ocispec.Platform{OS: "linux", Architecture: "arm64"})
	require.ErrorIs(t, err, oci.ErrPlatformNotFound)
	_, err = remote.ResolvePlatform(ctx, "missing", *linux.Platform)
	require.ErrorIs(t, err, oci.ErrNotFound)
	require.NotErrorIs(t, err, oci.ErrPlatformNotFound)
	for _, tag := range []string{"", index.Digest.String()} {
		require.ErrorIs(t, remote.Tag(ctx, index, tag), oci.ErrInvalidReference)
	}
	local := repositoryContent{}
	require.NoError(t, remote.PullGraph(ctx, local, index, 1))
	require.Equal(t, index.Digest, digest.FromBytes(local[index.Digest]))
	require.Equal(t, []byte("linux"), local[digest.FromString("linux")])
	require.Equal(t, []byte("windows"), local[digest.FromString("windows")])
}

func TestRemoteFetchManifestRejectsMismatchedContent(t *testing.T) {
	t.Parallel()

	expected := digest.FromString(`{"schemaVersion":2,"manifests":[]}`)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ocispec.MediaTypeImageIndex)
		w.Header().Set("Docker-Content-Digest", expected.String())
		_, err := fmt.Fprint(w, `{"schemaVersion":3,"manifests":[]}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)
	remote, err := oci.NewRemote(t.Context(), strings.TrimPrefix(server.URL, "https://"), "components", oci.RemoteOptions{InsecureSkipTLSVerify: true})
	require.NoError(t, err)
	_, err = remote.FetchManifest(t.Context(), "release")
	require.ErrorContains(t, err, "mismatched digest")

	reader, err := remote.Fetch(t.Context(), ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageIndex,
		Digest:    expected,
		Size:      int64(len(`{"schemaVersion":2,"manifests":[]}`)),
	})
	require.NoError(t, err)
	_, err = io.ReadAll(reader)
	require.ErrorContains(t, err, "mismatched digest")
	require.NoError(t, reader.Close())
}

func pushManifest(ctx context.Context, t *testing.T, remote *oci.Remote, contents string, platform ocispec.Platform) ocispec.Descriptor {
	t.Helper()

	config := []byte(`{}`)
	layer := []byte(contents)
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
	require.NoError(t, remote.PushGraph(ctx, source, root, oci.PushGraphOptions{}))
	resolved, err := remote.Resolve(ctx, root.Digest.String())
	require.NoError(t, err)
	require.Equal(t, root, resolved)
	root.Platform = &platform
	return root
}

func requireIndex(ctx context.Context, t *testing.T, remote *oci.Remote, descriptor ocispec.Descriptor, manifests ...ocispec.Descriptor) {
	t.Helper()

	body, err := remote.FetchManifest(ctx, descriptor.Digest.String())
	require.NoError(t, err)
	require.Equal(t, descriptor.Digest, digest.FromBytes(body))
	var index ocispec.Index
	require.NoError(t, json.Unmarshal(body, &index))
	require.ElementsMatch(t, manifests, index.Manifests)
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

func (s repositoryContent) Push(_ context.Context, desc ocispec.Descriptor, body io.Reader) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	s[desc.Digest] = data
	return nil
}
