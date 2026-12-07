// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/oras-project/oras-go/v3/errdef"
	orasremote "github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/ociref"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestCopyLayerBlobsCopiesOnlyRequestedLayers(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	ref := ociref.Reference{
		Registry:   testutil.SetupInMemoryRegistryDynamic(ctx, t),
		Repository: "packages",
		Tag:        "example",
	}
	cache := memory.New()
	remote, err := NewOrasRemote(ctx, ref, ocispec.Platform{}, WithPlainHTTP(true),
		WithCache(cache), WithRetryPolicy(testRetryPolicy(1)))
	require.NoError(t, err)

	source := memory.New()
	config := content.NewDescriptorFromBytes("application/vnd.zarf.package.config.v1+json", []byte("config"))
	requested := content.NewDescriptorFromBytes("application/vnd.zarf.package.layer.v1+tar", []byte("requested"))
	requested.Annotations = map[string]string{ocispec.AnnotationTitle: "requested.tar"}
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
	root, _, err := remote.FetchRootSnapshot(ctx)
	require.NoError(t, err)

	target := memory.New()
	copyOpts := remote.GetDefaultCopyOpts().CopyGraphOptions
	require.Equal(t, 6, copyOpts.Concurrency)
	copyOpts.Concurrency = 2
	copied := make(chan ocispec.Descriptor, 4)
	copyOpts.PostCopy = func(_ context.Context, desc ocispec.Descriptor) error {
		copied <- desc
		return nil
	}
	blobs, err := remote.CopyLayerBlobs(ctx, root, []ocispec.Descriptor{requested}, target, copyOpts, nil)
	require.NoError(t, err)
	require.Equal(t, []ocispec.Descriptor{requested}, blobs)
	require.Len(t, copied, 1)
	require.Equal(t, requested.Digest, (<-copied).Digest)
	exists, err := target.Exists(ctx, requested)
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = target.Exists(ctx, excluded)
	require.NoError(t, err)
	require.False(t, exists)
	cached, err := content.FetchAll(ctx, cache, requested)
	require.NoError(t, err)
	require.Equal(t, []byte("requested"), cached)

	t.Run("copies a missing layer when the destination already contains the manifest", func(t *testing.T) {
		destination := memory.New()
		manifestBytes, err := content.FetchAll(ctx, source, manifest)
		require.NoError(t, err)
		require.NoError(t, destination.Push(ctx, manifest, bytes.NewReader(manifestBytes)))

		_, err = remote.CopyLayerBlobs(ctx, root, []ocispec.Descriptor{requested}, destination, oras.DefaultCopyGraphOptions, nil)
		require.NoError(t, err)
		got, err := content.FetchAll(ctx, destination, requested)
		require.NoError(t, err)
		require.Equal(t, []byte("requested"), got)
	})

	t.Run("reports a requested descriptor outside the manifest layers", func(t *testing.T) {
		_, err := remote.CopyLayerBlobs(ctx, root, []ocispec.Descriptor{config}, memory.New(), oras.DefaultCopyGraphOptions, nil)
		require.ErrorIs(t, err, errdef.ErrNotFound)
		require.ErrorContains(t, err, config.Digest.String())
	})

	t.Run("rejects a malformed requested digest", func(t *testing.T) {
		malformed := requested
		malformed.Digest = "malformed"
		_, err := remote.CopyLayerBlobs(ctx, root, []ocispec.Descriptor{malformed}, memory.New(), oras.DefaultCopyGraphOptions, nil)
		require.ErrorContains(t, err, `invalid digest "malformed"`)
	})

	t.Run("returned manifests cannot change subsequent reads or copies", func(t *testing.T) {
		root, manifest, err := remote.FetchRootSnapshot(ctx)
		require.NoError(t, err)
		manifest.Layers[0].Annotations[ocispec.AnnotationTitle] = "changed.tar"
		manifest.Layers[0].Digest = excluded.Digest

		fresh, err := remote.FetchRoot(ctx)
		require.NoError(t, err)
		require.Equal(t, requested, fresh.Locate("requested.tar"))
		_, err = remote.CopyLayerBlobs(ctx, root, []ocispec.Descriptor{requested}, memory.New(), oras.DefaultCopyGraphOptions, nil)
		require.NoError(t, err)
	})

	t.Run("mounts only requested layers with progress enabled", func(t *testing.T) {
		destination, err := orasremote.NewRepository(ref.Registry + "/destination")
		require.NoError(t, err)
		destination.Registry.PlainHTTP = true
		opts := remote.GetDefaultCopyOpts().CopyGraphOptions
		opts.MountFrom = func(context.Context, ocispec.Descriptor) ([]string, error) {
			return []string{ref.Repository}, nil
		}
		mounted := make(chan ocispec.Descriptor, 4)
		opts.OnMounted = func(_ context.Context, desc ocispec.Descriptor) error {
			mounted <- desc
			return nil
		}
		_, err = remote.CopyLayerBlobs(ctx, root, []ocispec.Descriptor{requested}, destination, opts, func(int64, int64) {})
		require.NoError(t, err)
		require.Len(t, mounted, 1)
		require.Equal(t, requested.Digest, (<-mounted).Digest)
		exists, err := destination.Exists(ctx, requested)
		require.NoError(t, err)
		require.True(t, exists)
		exists, err = destination.Exists(ctx, excluded)
		require.NoError(t, err)
		require.False(t, exists)
	})
}

func TestCopyLayerBlobsReportsProgress(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		source := memory.New()
		data := []byte("layer content")
		layer := content.NewDescriptorFromBytes(ocispec.MediaTypeImageLayer, data)
		titled := layer
		titled.Annotations = map[string]string{ocispec.AnnotationTitle: "layer.tar"}
		require.NoError(t, source.Push(ctx, layer, bytes.NewReader(data)))
		manifest, err := oras.PackManifest(ctx, source, oras.PackManifestVersion1_1, "application/vnd.zarf.test", oras.PackManifestOptions{
			Layers: []ocispec.Descriptor{layer, titled},
		})
		require.NoError(t, err)
		body, err := content.FetchAll(ctx, source, manifest)
		require.NoError(t, err)

		remote, err := NewOrasRemote(ctx, ociref.Reference{Registry: "example.com", Repository: "packages", Tag: "latest"},
			ocispec.Platform{}, WithCache(source))
		require.NoError(t, err)
		remote.Repo().Registry.Client = staticResponseClient{body: body, desc: manifest}

		progress := make(chan [2]int64, 1)
		target := &progressCopyTarget{Target: memory.New(), progress: progress}
		report := func(transferred, total int64) {
			select {
			case progress <- [2]int64{transferred, total}:
			default:
			}
		}
		blobs, err := remote.CopyLayerBlobs(ctx, manifest, []ocispec.Descriptor{layer, titled}, target, remote.GetDefaultCopyOpts().CopyGraphOptions, report)
		require.NoError(t, err)
		require.Equal(t, []ocispec.Descriptor{titled}, blobs)
		require.Equal(t, [2]int64{layer.Size, layer.Size}, target.report)
	})
}

type progressCopyTarget struct {
	oras.Target
	progress <-chan [2]int64
	report   [2]int64
}

func (t *progressCopyTarget) Push(ctx context.Context, desc ocispec.Descriptor, reader io.Reader) error {
	if err := t.Target.Push(ctx, desc, reader); err != nil {
		return err
	}
	select {
	case t.report = <-t.progress:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWithCacheDirReusesLayerAcrossRemotes(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo := testutil.NewRepo(t, address+"/packages")
	layer := []byte("package layer")
	layerDesc := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageLayer, layer)
	manifest := testutil.PushSinglePlatformImageWithLayer(ctx, t, repo, "amd64", layerDesc)
	ref := ociref.Reference{Registry: address, Repository: "packages", Tag: "untagged", Digest: manifest.Digest.String()}

	cacheDir := t.TempDir()
	remote, err := NewOrasRemote(ctx, ref, PlatformForArch("amd64"), WithCacheDir(cacheDir), WithPlainHTTP(true))
	require.NoError(t, err)
	root, err := remote.ResolveRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, manifest.Digest, root.Digest)
	// Use an unreachable registry to verify that the second remote reads the
	// layer from the same cache directory.
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("registry unavailable")
	}}
	offline, err := NewOrasRemote(ctx, ref, PlatformForArch("amd64"),
		WithCacheDir(cacheDir), WithPlainHTTP(true), WithTransport(transport))
	require.NoError(t, err)

	reader, err := remote.Fetch(ctx, layerDesc)
	require.NoError(t, err)
	firstByte := make([]byte, 1)
	_, readErr := io.ReadFull(reader, firstByte)
	closeErr := reader.Close()
	require.NoError(t, readErr)
	require.Equal(t, layer[:1], firstByte)
	require.ErrorIs(t, closeErr, io.ErrUnexpectedEOF)
	_, err = offline.FetchLayer(ctx, layerDesc)
	require.ErrorContains(t, err, "registry unavailable")

	reader, err = remote.Fetch(ctx, layerDesc)
	require.NoError(t, err)
	verifier := content.NewVerifyReader(reader, layerDesc)
	got, readErr := io.ReadAll(verifier)
	verifyErr := verifier.Verify()
	closeErr = reader.Close()
	require.NoError(t, readErr)
	require.NoError(t, verifyErr)
	require.NoError(t, closeErr)
	require.Equal(t, layer, got)

	got, err = offline.FetchLayer(ctx, layerDesc)
	require.NoError(t, err)
	require.Equal(t, layer, got)
}
