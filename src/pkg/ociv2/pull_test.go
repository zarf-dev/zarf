// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestCopyToTargetCopiesOnlyRequestedLayers(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	ref := properties.Reference{
		Registry:   testutil.SetupInMemoryRegistryDynamic(ctx, t),
		Repository: "packages",
		Tag:        "example",
	}
	cache := memory.New()
	remote, err := NewOrasRemote(ref.String(), ocispec.Platform{}, WithPlainHTTP(true),
		WithCache(cache), WithRetryPolicy(testRetryPolicy(1)))
	require.NoError(t, err)

	source := memory.New()
	config := content.NewDescriptorFromBytes("application/vnd.zarf.package.config.v1+json", []byte("config"))
	requested := content.NewDescriptorFromBytes("application/vnd.zarf.package.layer.v1+tar", []byte("requested"))
	excluded := content.NewDescriptorFromBytes("application/vnd.zarf.package.layer.v1+tar", []byte("excluded"))
	require.NoError(t, source.Push(ctx, config, bytes.NewReader([]byte("config"))))
	require.NoError(t, source.Push(ctx, requested, bytes.NewReader([]byte("requested"))))
	require.NoError(t, source.Push(ctx, excluded, bytes.NewReader([]byte("excluded"))))
	manifest, err := oras.PackManifest(ctx, source, oras.PackManifestVersion1_1, "", oras.PackManifestOptions{
		Layers:           []ocispec.Descriptor{requested, excluded},
		ConfigDescriptor: &config,
	})
	require.NoError(t, err)
	require.NoError(t, source.Tag(ctx, manifest, ref.Tag))
	_, err = oras.Copy(ctx, source, ref.Tag, remote.Repo(), ref.Tag, remote.GetDefaultCopyOpts())
	require.NoError(t, err)

	target := memory.New()
	require.NoError(t, remote.CopyToTarget(ctx, []ocispec.Descriptor{requested}, target, remote.GetDefaultCopyOpts()))
	exists, err := target.Exists(ctx, requested)
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = target.Exists(ctx, excluded)
	require.NoError(t, err)
	require.False(t, exists)
	cached, err := content.FetchAll(ctx, cache, requested)
	require.NoError(t, err)
	require.Equal(t, []byte("requested"), cached)
}

func TestWithCacheDirReusesLayerAcrossRemotes(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo := testutil.NewRepo(t, address+"/packages")
	layer := []byte("package layer")
	layerDesc := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageLayer, layer)
	manifest := testutil.PushSinglePlatformImageWithLayer(ctx, t, repo, "amd64", layerDesc)
	ref := address + "/packages:untagged@" + manifest.Digest.String()

	cacheDir := t.TempDir()
	remote, err := NewOrasRemote(ref, PlatformForArch("amd64"), WithCacheDir(cacheDir), WithPlainHTTP(true))
	require.NoError(t, err)
	root, err := remote.ResolveRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, manifest.Digest, root.Digest)
	got, err := remote.FetchLayer(ctx, layerDesc)
	require.NoError(t, err)
	require.Equal(t, layer, got)

	// Use an unreachable registry to verify that the second remote reads the
	// layer from the same cache directory.
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("registry unavailable")
	}}
	offline, err := NewOrasRemote(ref, PlatformForArch("amd64"),
		WithCacheDir(cacheDir), WithPlainHTTP(true), WithTransport(transport))
	require.NoError(t, err)
	got, err = offline.FetchLayer(ctx, layerDesc)
	require.NoError(t, err)
	require.Equal(t, layer, got)
}
