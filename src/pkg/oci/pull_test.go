// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/file"
	"oras.land/oras-go/v2/content/memory"
	ociDirectory "oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry"
)

func TestPullLayersToDirCopiesOnlyRequestedLayers(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	repoRef := testutil.SetupInMemoryRegistryDynamic(ctx, t) + "/packages"
	repo := testutil.NewRepo(t, repoRef)
	const payload = "requested bytes"
	requested := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageLayer, []byte(payload))
	requested.Annotations = map[string]string{
		ocispec.AnnotationTitle: "nested/requested.tar",
		file.AnnotationUnpack:   "true",
	}
	excluded := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageLayer, []byte("excluded"))
	excluded.Annotations = map[string]string{ocispec.AnnotationTitle: "excluded.txt"}
	config := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageConfig, []byte("{}"))
	manifest := testutil.PushManifest(ctx, t, repo, config, []ocispec.Descriptor{requested, excluded})
	require.NoError(t, repo.Tag(ctx, manifest, "example"))

	cacheDir := t.TempDir()
	cacheModifier, err := WithCacheDir(cacheDir)
	require.NoError(t, err)
	remote, err := NewOrasRemote(repoRef+":example", ocispec.Platform{}, WithPlainHTTP(true), cacheModifier)
	require.NoError(t, err)

	dir := filepath.Join(t.TempDir(), "pulled")
	layers := []ocispec.Descriptor{{Digest: requested.Digest}}
	require.NoError(t, remote.PullLayersToDir(ctx, dir, layers, 2))
	got, err := os.ReadFile(filepath.Join(dir, "nested", "requested.tar"))
	require.NoError(t, err)
	require.Equal(t, payload, string(got))
	require.NoFileExists(t, filepath.Join(dir, "excluded.txt"))
	cache, err := ociDirectory.NewStorage(cacheDir)
	require.NoError(t, err)
	cached, err := content.FetchAll(ctx, cache, requested)
	require.NoError(t, err)
	require.Equal(t, payload, string(cached))
}

func TestCopyToTargetCopiesOnlyRequestedLayers(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	ref := registry.Reference{
		Registry:   testutil.SetupInMemoryRegistryDynamic(ctx, t),
		Repository: "packages",
		Reference:  "example",
	}
	cacheDir := filepath.Join(t.TempDir(), "cache")
	cacheModifier, err := WithCacheDir(cacheDir)
	require.NoError(t, err)
	remote, err := NewOrasRemote(ref.String(), ocispec.Platform{}, WithPlainHTTP(true),
		cacheModifier, WithRetryPolicy(testRetryPolicy(1)))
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
	require.NoError(t, source.Tag(ctx, manifest, ref.Reference))
	repo := testutil.NewRepo(t, ref.String())
	_, err = oras.Copy(ctx, source, ref.Reference, repo, ref.Reference, oras.DefaultCopyOptions)
	require.NoError(t, err)

	target := memory.New()
	opts := remote.GetDefaultCopyOpts()
	opts.Concurrency = 1
	require.NoError(t, remote.CopyToTarget(ctx, []ocispec.Descriptor{requested}, target, opts))
	exists, err := target.Exists(ctx, requested)
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = target.Exists(ctx, excluded)
	require.NoError(t, err)
	require.False(t, exists)
	cache, err := ociDirectory.NewStorage(cacheDir)
	require.NoError(t, err)
	cached, err := content.FetchAll(ctx, cache, requested)
	require.NoError(t, err)
	require.Equal(t, []byte("requested"), cached)
}
