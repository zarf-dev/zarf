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
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/registry"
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
}

func TestRemotePushIndexToTag(t *testing.T) {
	t.Parallel()

	index := ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    digest.FromString("unpublished manifest"),
			Size:      int64(len("unpublished manifest")),
		}},
	}
	data, err := json.Marshal(index)
	require.NoError(t, err)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/v2/packages/manifests/release", r.URL.Path)
		assert.Equal(t, ocispec.MediaTypeImageIndex, r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, data, body)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(server.Close)
	remote, err := oci.NewRemote(t.Context(), strings.TrimPrefix(server.URL, "https://"), "packages", oci.RemoteOptions{
		RegistryClient: server.Client(),
	})
	require.NoError(t, err)

	for _, tag := range []string{"", digest.FromBytes(data).String()} {
		_, err := remote.PushIndexToTag(t.Context(), index, tag)
		require.ErrorIs(t, err, oci.ErrInvalidReference)
	}
	desc, err := remote.PushIndexToTag(t.Context(), index, "release")
	require.NoError(t, err)
	require.Equal(t, ocispec.Descriptor{MediaType: ocispec.MediaTypeImageIndex, Digest: digest.FromBytes(data), Size: int64(len(data))}, desc)
	require.EqualValues(t, 1, requests.Load())
}

func TestRemoteDiscoversLiveReferrers(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	host := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo := testutil.NewRepo(t, host+"/bundles")
	subject := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	remote, err := oci.NewRemote(ctx, host, "bundles", oci.RemoteOptions{AllowPlainHTTP: true, CacheDir: t.TempDir()})
	require.NoError(t, err)
	const signatureType = "application/vnd.example.signature"
	refs, err := registry.Referrers(ctx, remote, subject, signatureType)
	require.NoError(t, err)
	require.Empty(t, refs)

	packOpts := oras.PackManifestOptions{Subject: &subject}
	signature, err := oras.PackManifest(ctx, repo, oras.PackManifestVersion1_1, signatureType, packOpts)
	require.NoError(t, err)
	attestation, err := oras.PackManifest(ctx, repo, oras.PackManifestVersion1_1, "application/vnd.example.attestation", packOpts)
	require.NoError(t, err)

	refs, err = registry.Referrers(ctx, remote, subject, signatureType)
	require.NoError(t, err)
	require.Len(t, refs, 1)
	require.Equal(t, signature.Digest, refs[0].Digest)
	predecessors, err := remote.Predecessors(ctx, subject)
	require.NoError(t, err)
	require.Len(t, predecessors, 2)
	require.ElementsMatch(t, []digest.Digest{signature.Digest, attestation.Digest}, []digest.Digest{predecessors[0].Digest, predecessors[1].Digest})
}

func TestRemoteResumesBlobWithRegistryClient(t *testing.T) {
	dockerConfig := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dockerConfig)
	require.NoError(t, os.WriteFile(filepath.Join(dockerConfig, "config.json"), []byte("invalid JSON"), 0o600))

	data := []byte("resumable cached blob")
	desc := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageLayer, Digest: digest.FromBytes(data), Size: int64(len(data))}
	var fullGets, rangeGets atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		if header := r.Header.Get("Range"); header != "" {
			rangeGets.Add(1)
			assert.Equal(t, fmt.Sprintf("bytes=3-%d", len(data)-1), header)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 3-%d/%d", len(data)-1, len(data)))
			w.Header().Set("Content-Length", fmt.Sprint(len(data)-3))
			w.WriteHeader(http.StatusPartialContent)
			_, err := w.Write(data[3:])
			assert.NoError(t, err)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		if fullGets.Add(1) == 1 {
			_, err := w.Write(data[:3])
			assert.NoError(t, err)
			assert.NoError(t, http.NewResponseController(w).Flush())
			panic(http.ErrAbortHandler)
		}
		_, err := w.Write(data)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	var readRetries int
	remote, err := oci.NewRemote(t.Context(), strings.TrimPrefix(server.URL, "https://"), "packages", oci.RemoteOptions{
		RegistryClient: server.Client(),
		CacheDir:       t.TempDir(),
		ReadRetryPolicy: func(attempt int, err error) (time.Duration, error) {
			readRetries++
			require.Zero(t, attempt)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			return 0, nil
		},
	})
	require.NoError(t, err)
	_, err = remote.Resolve(t.Context(), "release")
	require.ErrorContains(t, err, "503")
	require.Zero(t, readRetries)

	readBlob := func() {
		t.Helper()
		reader, err := remote.Fetch(t.Context(), desc)
		require.NoError(t, err)
		got, err := io.ReadAll(reader)
		closeErr := reader.Close()
		require.NoError(t, err)
		require.NoError(t, closeErr)
		require.Equal(t, data, got)
	}
	readBlob()
	fullRequests := fullGets.Load()
	readBlob()
	require.Equal(t, fullRequests, fullGets.Load())
	require.Equal(t, 1, readRetries)
	require.EqualValues(t, 1, rangeGets.Load())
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
	require.NoError(t, remote.Push(ctx, manifest.Config, bytes.NewReader(config)))
	layerPath := filepath.Join(t.TempDir(), "layer")
	require.NoError(t, os.WriteFile(layerPath, layer, 0o600))
	layerFile, err := os.Open(layerPath)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, layerFile.Close()) })
	require.NoError(t, remote.Push(ctx, manifest.Layers[0], layerFile))
	require.NoError(t, remote.Push(ctx, root, bytes.NewReader(manifestBytes)))

	reader, err := remote.Fetch(ctx, manifest.Layers[0])
	require.NoError(t, err)
	fetched, err := io.ReadAll(reader)
	closeErr := reader.Close()
	require.NoError(t, err)
	require.NoError(t, closeErr)
	require.Equal(t, layer, fetched)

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
