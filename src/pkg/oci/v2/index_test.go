// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/stretchr/testify/require"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestStageIndexAndTag(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	ref := ociref.Reference{
		Registry:   testutil.SetupInMemoryRegistryDynamic(ctx, t),
		Repository: "components",
		Tag:        "example",
	}
	amd64, err := NewOrasRemote(ctx, ref, ocispec.Platform{Architecture: "amd64"}, WithPlainHTTP(true))
	require.NoError(t, err)
	armRef := ref
	armRef.Tag = "other"
	arm64, err := NewOrasRemote(ctx, armRef, ocispec.Platform{Architecture: "arm64"}, WithPlainHTTP(true))
	require.NoError(t, err)

	amd64First := pushManifest(ctx, t, amd64, "amd64-first")
	index, err := amd64.StageIndex(ctx, ref.Tag, amd64First)
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, index.MediaType)
	require.Equal(t, index.Digest, resolveDescriptor(ctx, t, amd64, index.Digest.String()).Digest)
	_, err = amd64.Repo().Resolve(ctx, ref.Tag)
	require.ErrorIs(t, err, errdef.ErrNotFound)
	require.NoError(t, amd64.Tag(ctx, index, ref.Tag))
	require.Equal(t, index.Digest, resolveDescriptor(ctx, t, amd64, ref.Tag).Digest)
	root, err := amd64.FetchRoot(ctx)
	require.NoError(t, err)

	arm64Manifest := pushManifest(ctx, t, arm64, "arm64")
	previousIndex := index
	index, err = arm64.StageIndex(ctx, ref.Tag, arm64Manifest)
	require.NoError(t, err)
	require.Equal(t, previousIndex.Digest, resolveDescriptor(ctx, t, arm64, ref.Tag).Digest)
	require.Equal(t, armRef, arm64.Reference())
	require.NoError(t, arm64.Tag(ctx, index, ref.Tag))
	require.Equal(t, armRef, arm64.Reference())
	require.Equal(t, index.Digest, resolveDescriptor(ctx, t, arm64, ref.Tag).Digest)
	requireIndexManifests(t, readIndex(ctx, t, arm64, ref.Tag), map[string]ocispec.Descriptor{
		"amd64": amd64First,
		"arm64": arm64Manifest,
	})

	amd64Replacement := pushManifest(ctx, t, amd64, "amd64-replacement")
	previousIndex = index
	index, err = amd64.StageIndex(ctx, ref.Tag, amd64Replacement)
	require.NoError(t, err)
	require.Equal(t, previousIndex.Digest, resolveDescriptor(ctx, t, amd64, ref.Tag).Digest)

	corrupt := index
	corrupt.Data = bytes.Clone(index.Data)
	corrupt.Data[0] ^= 1
	require.ErrorIs(t, amd64.Tag(ctx, corrupt, ref.Tag), content.ErrMismatchedDigest)
	require.Equal(t, previousIndex.Digest, resolveDescriptor(ctx, t, amd64, ref.Tag).Digest)

	require.NoError(t, amd64.Tag(ctx, index, ref.Tag))
	require.Equal(t, ref, amd64.Reference())
	require.Equal(t, index.Digest, resolveDescriptor(ctx, t, amd64, ref.Tag).Digest)
	requireIndexManifests(t, readIndex(ctx, t, amd64, ref.Tag), map[string]ocispec.Descriptor{
		"amd64": amd64Replacement,
		"arm64": arm64Manifest,
	})
	newRoot, err := amd64.FetchRoot(ctx)
	require.NoError(t, err)
	require.NotEqual(t, root.Config.Digest, newRoot.Config.Digest)
	replacement, err := amd64.FetchManifest(ctx, amd64Replacement)
	require.NoError(t, err)
	require.Equal(t, replacement.Config.Digest, newRoot.Config.Digest)
}

func TestStageIndexRejectsMismatchedDescriptor(t *testing.T) {
	t.Parallel()

	expected := []byte(`{"schemaVersion":2,"manifests":[]}`)
	received := []byte(`{"schemaVersion":3,"manifests":[]}`)
	descriptor := content.NewDescriptorFromBytes(ocispec.MediaTypeImageIndex, expected)
	remote, err := NewOrasRemote(t.Context(), ociref.Reference{Registry: "example.com", Repository: "components", Tag: "original"}, ocispec.Platform{Architecture: "amd64"}, WithPlainHTTP(true))
	require.NoError(t, err)
	remote.Repo().Registry.Client = staticResponseClient{body: received, desc: descriptor}

	original := remote.Reference()
	_, err = remote.StageIndex(t.Context(), "example", ocispec.Descriptor{})
	require.ErrorIs(t, err, content.ErrMismatchedDigest)
	require.Equal(t, original, remote.Reference())
}

type staticResponseClient struct {
	body []byte
	desc ocispec.Descriptor
}

func (c staticResponseClient) Do(request *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(len(c.body)),
		Header: http.Header{
			"Content-Type":          []string{c.desc.MediaType},
			"Docker-Content-Digest": []string{c.desc.Digest.String()},
		},
		Body:    io.NopCloser(bytes.NewReader(c.body)),
		Request: request,
	}, nil
}

func pushManifest(ctx context.Context, t *testing.T, remote *OrasRemote, contents string) ocispec.Descriptor {
	t.Helper()

	store := memory.New()
	config := content.NewDescriptorFromBytes("application/vnd.zarf.component.test.config.v1+json", []byte(contents))
	require.NoError(t, store.Push(ctx, config, bytes.NewReader([]byte(contents))))
	manifest, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, "", oras.PackManifestOptions{
		ConfigDescriptor: &config,
	})
	require.NoError(t, err)
	require.NoError(t, store.Tag(ctx, manifest, manifest.Digest.String()))
	_, err = oras.Copy(ctx, store, manifest.Digest.String(), remote.Repo(), "", remote.GetDefaultCopyOpts())
	require.NoError(t, err)
	return manifest
}

func resolveDescriptor(ctx context.Context, t *testing.T, remote *OrasRemote, tag string) ocispec.Descriptor {
	t.Helper()

	descriptor, err := remote.Repo().Resolve(ctx, tag)
	require.NoError(t, err)
	return descriptor
}

func readIndex(ctx context.Context, t *testing.T, remote *OrasRemote, tag string) ocispec.Index {
	t.Helper()

	descriptor, reader, err := remote.Repo().FetchReference(ctx, tag)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	require.Equal(t, ocispec.MediaTypeImageIndex, descriptor.MediaType)
	indexBytes, err := io.ReadAll(reader)
	require.NoError(t, err)

	var index ocispec.Index
	require.NoError(t, json.Unmarshal(indexBytes, &index))
	return index
}

func requireIndexManifests(t *testing.T, index ocispec.Index, expected map[string]ocispec.Descriptor) {
	t.Helper()

	actual := make(map[string]ocispec.Descriptor, len(index.Manifests))
	for _, manifest := range index.Manifests {
		require.NotNil(t, manifest.Platform)
		actual[manifest.Platform.Architecture] = manifest
	}
	require.Len(t, actual, len(expected))
	for architecture, descriptor := range expected {
		actualDescriptor, found := actual[architecture]
		require.Truef(t, found, "missing platform %q", architecture)
		require.Equal(t, descriptor.Digest, actualDescriptor.Digest)
		require.Equal(t, descriptor.Size, actualDescriptor.Size)
	}
}
