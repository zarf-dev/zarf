// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
)

func TestPushUpdatedIndex(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	ref := Reference{
		Registry:   testutil.SetupInMemoryRegistryDynamic(ctx, t),
		Repository: "components",
		Tag:        "example",
	}
	remote, err := NewOrasRemote(ref.String(), ocispec.Platform{OS: "linux", Architecture: "amd64"}, WithPlainHTTP(true))
	require.NoError(t, err)

	amd64First := pushManifest(ctx, t, remote, "amd64-first")
	amd64First.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64", Variant: "v1"}
	indexDescriptor, err := remote.PushUpdatedIndex(ctx, ref.Tag, amd64First)
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, indexDescriptor.MediaType)
	_, err = remote.Resolve(ctx, ref.Tag)
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, indexDescriptor, resolveDescriptor(ctx, t, remote, indexDescriptor.Digest.String()))
	requireIndexManifests(ctx, t, remote, indexDescriptor, amd64First)
	require.NoError(t, remote.Tag(ctx, indexDescriptor, ref.Tag))
	require.Equal(t, indexDescriptor, resolveDescriptor(ctx, t, remote, ref.Tag))
	root, err := remote.FetchRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, digest.FromString("amd64-first"), root.Config.Digest)

	arm64 := pushManifest(ctx, t, remote, "arm64")
	arm64.Platform = &ocispec.Platform{Architecture: "arm64"}
	previousIndex := indexDescriptor
	indexDescriptor, err = remote.PushUpdatedIndex(ctx, ref.Tag, arm64)
	require.NoError(t, err)
	require.Equal(t, previousIndex, resolveDescriptor(ctx, t, remote, ref.Tag))
	require.NoError(t, remote.Tag(ctx, indexDescriptor, ref.Tag))
	require.Equal(t, indexDescriptor, resolveDescriptor(ctx, t, remote, ref.Tag))
	requireIndexManifests(ctx, t, remote, indexDescriptor, amd64First, arm64)

	amd64Replacement := pushManifest(ctx, t, remote, "amd64-replacement")
	amd64Replacement.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64", Variant: "v2"}
	previousIndex = indexDescriptor
	indexDescriptor, err = remote.PushUpdatedIndex(ctx, ref.Tag, amd64Replacement)
	require.NoError(t, err)
	require.Equal(t, previousIndex, resolveDescriptor(ctx, t, remote, ref.Tag))
	root, err = remote.FetchRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, digest.FromString("amd64-first"), root.Config.Digest)
	require.NoError(t, remote.Tag(ctx, indexDescriptor, ref.Tag))
	require.Equal(t, indexDescriptor, resolveDescriptor(ctx, t, remote, ref.Tag))
	requireIndexManifests(ctx, t, remote, indexDescriptor, amd64Replacement, arm64)
	root, err = remote.FetchRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, digest.FromString("amd64-replacement"), root.Config.Digest)

	require.NoError(t, remote.Tag(ctx, amd64Replacement, "single"))
	require.Equal(t, ref, remote.Reference())
	_, err = remote.PushUpdatedIndex(ctx, "single", arm64)
	require.ErrorContains(t, err, "not an image index")
	require.Equal(t, amd64Replacement.Digest, resolveDescriptor(ctx, t, remote, "single").Digest)
}

func TestPushUpdatedIndexRejectsMismatchedContent(t *testing.T) {
	t.Parallel()

	expected := []byte(`{"schemaVersion":2,"manifests":[]}`)
	received := []byte(`{"schemaVersion":3,"manifests":[]}`)
	descriptor := content.NewDescriptorFromBytes(ocispec.MediaTypeImageIndex, expected)
	remote, err := NewOrasRemote("example.com/components", ocispec.Platform{}, WithRegistryClient(staticResponseClient{
		body:   received,
		digest: descriptor.Digest.String(),
	}))
	require.NoError(t, err)
	descriptor.Platform = &ocispec.Platform{Architecture: "amd64"}

	_, err = remote.PushUpdatedIndex(t.Context(), "example", descriptor)
	require.ErrorIs(t, err, content.ErrMismatchedDigest)
}

func TestIndexPublishingRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	host := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	remote, err := NewOrasRemote(host+"/components", ocispec.Platform{}, WithPlainHTTP(true))
	require.NoError(t, err)
	manifest := pushManifest(ctx, t, remote, "amd64")

	_, err = remote.PushUpdatedIndex(ctx, "example", manifest)
	require.ErrorContains(t, err, "platform architecture is required")
	manifest.Platform = &ocispec.Platform{OS: "linux"}
	_, err = remote.PushUpdatedIndex(ctx, "example", manifest)
	require.ErrorContains(t, err, "platform architecture is required")

	manifest.Platform.Architecture = "amd64"
	for _, tag := range []string{"", manifest.Digest.String()} {
		_, err := remote.PushUpdatedIndex(ctx, tag, manifest)
		require.ErrorIs(t, err, ErrInvalidReference)
		require.ErrorIs(t, remote.Tag(ctx, manifest, tag), ErrInvalidReference)
	}
}

type staticResponseClient struct {
	body   []byte
	digest string
}

func (c staticResponseClient) Do(request *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(len(c.body)),
		Header: http.Header{
			"Content-Type":          []string{ocispec.MediaTypeImageIndex},
			"Docker-Content-Digest": []string{c.digest},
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
	_, err = oras.Copy(ctx, store, manifest.Digest.String(), remote.Repo(), "", oras.DefaultCopyOptions)
	require.NoError(t, err)
	return manifest
}

func resolveDescriptor(ctx context.Context, t *testing.T, remote *OrasRemote, reference string) ocispec.Descriptor {
	t.Helper()

	descriptor, err := remote.Resolve(ctx, reference)
	require.NoError(t, err)
	return descriptor
}

func requireIndexManifests(ctx context.Context, t *testing.T, remote *OrasRemote, descriptor ocispec.Descriptor, expected ...ocispec.Descriptor) {
	t.Helper()

	index, err := FetchAndUnmarshal[ocispec.Index](ctx, remote, json.Unmarshal, descriptor)
	require.NoError(t, err)
	require.ElementsMatch(t, expected, index.Manifests)
}
