// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package images provides functions for building and pushing images.
package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2/registry/remote"
)

// requireManifestBlobs asserts the manifest blob at digest is on disk in destDir along with its
// config and every layer. Returns the parsed manifest so callers can make test-specific assertions.
func requireManifestBlobs(t *testing.T, destDir, digest string) ocispec.Manifest {
	t.Helper()
	path := filepath.Join(destDir, "blobs", "sha256", strings.TrimPrefix(digest, "sha256:"))
	require.FileExists(t, path)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var m ocispec.Manifest
	require.NoError(t, json.Unmarshal(b, &m))
	require.FileExists(t, filepath.Join(destDir, "blobs", "sha256", m.Config.Digest.Hex()))
	for _, layer := range m.Layers {
		require.FileExists(t, filepath.Join(destDir, "blobs", "sha256", layer.Digest.Hex()))
	}
	return m
}

// requireIndexBlobs asserts the index blob at digest is on disk and every descendant (nested
// indexes + leaf manifests with their config/layers) is too. Returns the parsed top-level index.
func requireIndexBlobs(t *testing.T, destDir, digest string) ocispec.Index {
	t.Helper()
	path := filepath.Join(destDir, "blobs", "sha256", strings.TrimPrefix(digest, "sha256:"))
	require.FileExists(t, path)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var idx ocispec.Index
	require.NoError(t, json.Unmarshal(b, &idx))
	for _, child := range idx.Manifests {
		if IsIndex(child.MediaType) {
			requireIndexBlobs(t, destDir, child.Digest.String())
			continue
		}
		requireManifestBlobs(t, destDir, child.Digest.String())
	}
	return idx
}

// pushDockerManifestList pushes a Docker-mediaType manifest list to exercise isIndex's docker path.
func pushDockerManifestList(ctx context.Context, t *testing.T, repo *remote.Repository, children []ocispec.Descriptor) ocispec.Descriptor {
	t.Helper()
	list := struct {
		specs.Versioned
		MediaType string               `json:"mediaType"`
		Manifests []ocispec.Descriptor `json:"manifests"`
	}{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: DockerMediaTypeManifestList,
		Manifests: children,
	}
	body, err := json.Marshal(list)
	require.NoError(t, err)
	desc := ocispec.Descriptor{
		MediaType: DockerMediaTypeManifestList,
		Digest:    digest.FromBytes(body),
		Size:      int64(len(body)),
	}
	require.NoError(t, repo.Push(ctx, desc, bytes.NewReader(body)))
	return desc
}

func TestCheckForIndex(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	platforms := []ocispec.Platform{
		{OS: "linux", Architecture: "amd64"},
		{OS: "linux", Architecture: "arm64"},
	}

	ociRepo := testutil.NewRepo(t, upstream+"/fixtures/idx")
	ociChildren := make([]ocispec.Descriptor, 0, len(platforms))
	for _, p := range platforms {
		desc := testutil.PushSinglePlatformImage(ctx, t, ociRepo, p.Architecture)
		desc.Platform = &p
		ociChildren = append(ociChildren, desc)
	}
	ociIdx := testutil.PushIndex(ctx, t, ociRepo, ociChildren)
	require.NoError(t, ociRepo.Tag(ctx, ociIdx, "v1"))

	dockerRepo := testutil.NewRepo(t, upstream+"/fixtures/docker-list")
	dockerChildren := make([]ocispec.Descriptor, 0, len(platforms))
	for _, p := range platforms {
		desc := testutil.PushSinglePlatformImage(ctx, t, dockerRepo, p.Architecture)
		desc.Platform = &p
		dockerChildren = append(dockerChildren, desc)
	}
	dockerList := pushDockerManifestList(ctx, t, dockerRepo, dockerChildren)
	require.NoError(t, dockerRepo.Tag(ctx, dockerList, "v1"))

	nestedIdxDigest := testutil.PushNestedIndex(ctx, t, upstream+"/fixtures/nested-idx", "v1", platforms)

	manifestDigest := testutil.PushImage(ctx, t, upstream+"/fixtures/img", "v1")

	testCases := []struct {
		name string
		ref  string
	}{
		{
			name: "oci index sha",
			ref:  fmt.Sprintf("%s/fixtures/idx@%s", upstream, ociIdx.Digest),
		},
		{
			name: "docker manifest list",
			ref:  fmt.Sprintf("%s/fixtures/docker-list@%s", upstream, dockerList.Digest),
		},
		{
			name: "nested oci index sha",
			ref:  fmt.Sprintf("%s/fixtures/nested-idx@%s", upstream, nestedIdxDigest),
		},
		{
			name: "image manifest by tag",
			ref:  fmt.Sprintf("%s/fixtures/img:v1", upstream),
		},
		{
			name: "image manifest by digest",
			ref:  fmt.Sprintf("%s/fixtures/img@%s", upstream, manifestDigest),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			refInfo, err := transform.ParseImageRef(tc.ref)
			require.NoError(t, err)

			cacheDir := t.TempDir()
			dstDir := t.TempDir()
			opts := PullOptions{
				Arch:           "amd64",
				CacheDirectory: cacheDir,
				PlainHTTP:      true,
			}
			_, err = Pull(ctx, []ImageRequest{{Image: refInfo}}, dstDir, opts)
			require.NoError(t, err)

			idx, err := getIndexFromOCILayout(dstDir)
			require.NoError(t, err)
			var top *ocispec.Descriptor
			for i := range idx.Manifests {
				if idx.Manifests[i].Annotations[ocispec.AnnotationRefName] == refInfo.Reference {
					top = &idx.Manifests[i]
					break
				}
			}
			require.NotNil(t, top, "no manifest tagged with ref %s in %v", refInfo.Reference, idx.Manifests)
			if IsIndex(top.MediaType) {
				requireIndexBlobs(t, dstDir, top.Digest.String())
				return
			}
			requireManifestBlobs(t, dstDir, top.Digest.String())
		})
	}
}

func TestPull(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	testutil.PushImage(ctx, t, upstream+"/fixtures/container", "0.0.1")
	testutil.PushImage(ctx, t, upstream+"/fixtures/sig", "v1.sig")
	testutil.PushImage(ctx, t, upstream+"/fixtures/helm", "6.4.0")
	shaDigest := testutil.PushImage(ctx, t, upstream+"/fixtures/sha-pinned", "ignored")

	overrideUpstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	testutil.PushImage(ctx, t, overrideUpstream+"/library/podinfo", "6.4.0")

	testCases := []struct {
		name              string
		refs              []string
		registryOverrides []RegistryOverride
		expectErr         bool
	}{
		{
			name: "pull a container image, a cosign-style signature, a chart-style image, and a sha'd image",
			refs: []string{
				fmt.Sprintf("%s/fixtures/container:0.0.1", upstream),
				fmt.Sprintf("%s/fixtures/sig:v1.sig", upstream),
				fmt.Sprintf("%s/fixtures/helm:6.4.0", upstream),
				fmt.Sprintf("%s/fixtures/sha-pinned@%s", upstream, shaDigest),
			},
		},
		{
			name: "error when pulling an image that doesn't exist",
			refs: []string{
				fmt.Sprintf("%s/fixtures/missing:does-not-exist", upstream),
			},
			expectErr: true,
		},
		{
			name: "test registry overrides",
			refs: []string{
				"fake.example/library/podinfo:6.4.0",
			},
			registryOverrides: []RegistryOverride{
				{
					Source:   "fake.example",
					Override: overrideUpstream,
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var images []ImageRequest
			for _, ref := range tc.refs {
				image, err := transform.ParseImageRef(ref)
				require.NoError(t, err)
				images = append(images, ImageRequest{
					Image:  image,
					Source: api.ImageSourceRegistry,
				})
			}

			destDir := t.TempDir()
			cacheDir := t.TempDir()
			opts := PullOptions{
				CacheDirectory:    cacheDir,
				RegistryOverrides: tc.registryOverrides,
				Arch:              "amd64",
				PlainHTTP:         true,
			}

			pulled, err := Pull(ctx, images, destDir, opts)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, pulled, len(images))
			for _, pulledImage := range pulled {
				require.Contains(t, images, ImageRequest{Image: pulledImage.Image, Source: api.ImageSourceRegistry})
			}

			idx, err := getIndexFromOCILayout(filepath.Join(destDir))
			require.NoError(t, err)
			var expectedImageAnnotations []map[string]string
			for _, ref := range images {
				expectedAnnotations := map[string]string{
					ocispec.AnnotationRefName:       ref.Image.Reference,
					ocispec.AnnotationBaseImageName: ref.Image.Reference,
				}
				expectedImageAnnotations = append(expectedImageAnnotations, expectedAnnotations)
			}
			var actualImageAnnotations []map[string]string
			for _, manifest := range idx.Manifests {
				actualImageAnnotations = append(actualImageAnnotations, manifest.Annotations)
			}
			require.ElementsMatch(t, expectedImageAnnotations, actualImageAnnotations)

			// Make sure all the layers of the image are pulled in (including the shared cache).
			for _, manifestDesc := range idx.Manifests {
				m := requireManifestBlobs(t, destDir, manifestDesc.Digest.String())
				for _, layer := range m.Layers {
					require.FileExists(t, filepath.Join(cacheDir, fmt.Sprintf("blobs/sha256/%s", layer.Digest.Hex())))
				}
			}
		})
	}
}

func TestPull_LocalhostAutoDetectsPlainHTTPWithoutFlag(t *testing.T) {
	// A localhost registry must be reachable over plain HTTP even when the caller
	// never set PlainHTTP, matching Push's long-standing localhost auto-detection.
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	repo := testutil.NewRepo(t, upstream+"/fixtures/local")
	config := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageConfig, []byte(`{"architecture":"amd64"}`))
	manifest := testutil.PushManifest(ctx, t, repo, config, nil)
	require.NoError(t, repo.Tag(ctx, manifest, "v1"))

	ref, err := transform.ParseImageRef(fmt.Sprintf("%s/fixtures/local:v1", upstream))
	require.NoError(t, err)

	destDir := t.TempDir()
	_, err = Pull(ctx, []ImageRequest{{Image: ref}}, destDir, PullOptions{
		CacheDirectory: t.TempDir(),
		Arch:           "amd64",
		// PlainHTTP intentionally left false: localhost must be auto-detected.
	})
	require.NoError(t, err)
	requireManifestBlobs(t, destDir, manifest.Digest.String())
}

func TestPull_RegistrySourceDoesNotUseDaemonFallback(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	registryHost := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	image, err := transform.ParseImageRef(registryHost + "/missing/image:v1")
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		source api.ImageSource
	}{
		{name: "omitted source"},
		{name: "registry source", source: api.ImageSourceRegistry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Pull(ctx, []ImageRequest{{Image: image, Source: tc.source}}, t.TempDir(), PullOptions{
				Arch:           "amd64",
				CacheDirectory: t.TempDir(),
			})
			require.ErrorContains(t, err, "unable to fetch registry image")
		})
	}
}

func TestPull_RejectsConflictingSources(t *testing.T) {
	t.Parallel()
	image, err := transform.ParseImageRef("registry.example.com/team/app:v1")
	require.NoError(t, err)
	for _, sources := range [][2]api.ImageSource{
		{api.ImageSourceRegistry, api.ImageSourceDaemon},
		{api.ImageSourceRegistryDaemonFallback, api.ImageSourceRegistry},
		{"", api.ImageSourceDaemon},
	} {
		_, err := Pull(testutil.TestContext(t), []ImageRequest{
			{Image: image, Source: sources[0]},
			{Image: image, Source: sources[1]},
		}, t.TempDir(), PullOptions{CacheDirectory: t.TempDir()})
		require.ErrorContains(t, err, "conflicting sources")
	}
}

func TestPull_ManifestDigestPin(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	repo := testutil.NewRepo(t, upstream+"/fixtures/app")
	var children []ocispec.Descriptor
	for _, arch := range []string{"amd64", "arm64"} {
		desc := testutil.PushSinglePlatformImage(ctx, t, repo, arch)
		desc.Platform = &ocispec.Platform{OS: "linux", Architecture: arch}
		children = append(children, desc)
	}
	index := testutil.PushIndex(ctx, t, repo, children)
	require.NoError(t, repo.Tag(ctx, index, "1.0"))
	pinned := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	other := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")

	ref, err := transform.ParseImageRef(upstream + "/fixtures/app:1.0")
	require.NoError(t, err)
	pull := func(requests ...ImageRequest) (string, error) {
		dst := t.TempDir()
		_, err := Pull(ctx, requests, dst, PullOptions{Arch: "amd64", CacheDirectory: t.TempDir()})
		return dst, err
	}

	t.Run("pinned request selects manifest instead of tag target", func(t *testing.T) {
		t.Parallel()
		dst, err := pull(ImageRequest{Image: ref}, ImageRequest{Image: ref, ManifestDigest: pinned.Digest.String()})
		require.NoError(t, err)
		b, err := os.ReadFile(filepath.Join(dst, "index.json"))
		require.NoError(t, err)
		var idx ocispec.Index
		require.NoError(t, json.Unmarshal(b, &idx))
		var roots []string
		for _, desc := range idx.Manifests {
			if desc.Annotations[ocispec.AnnotationRefName] == ref.Reference {
				roots = append(roots, desc.Digest.String())
			}
		}
		require.Equal(t, []string{pinned.Digest.String()}, roots)
	})
	t.Run("index digest is rejected", func(t *testing.T) {
		t.Parallel()
		_, err := pull(ImageRequest{Image: ref, ManifestDigest: index.Digest.String()})
		require.ErrorContains(t, err, "does not identify an image manifest")
	})
	t.Run("conflicting pins are rejected", func(t *testing.T) {
		t.Parallel()
		_, err := pull(
			ImageRequest{Image: ref, ManifestDigest: pinned.Digest.String()},
			ImageRequest{Image: ref, ManifestDigest: other.Digest.String()},
		)
		require.ErrorContains(t, err, "conflicting manifest digests")
	})
}

// syncWriter serializes writes from Pull's concurrent goroutines into one buffer.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestPull_ManifestDigestPinWarnsWhenTagMoves(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	repo := testutil.NewRepo(t, upstream+"/fixtures/drift")
	child := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	child.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	index := testutil.PushIndex(ctx, t, repo, []ocispec.Descriptor{child})
	require.NoError(t, repo.Tag(ctx, index, "index"))
	direct := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	require.NoError(t, repo.Tag(ctx, direct, "direct"))
	moved := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")

	const warning = "tag no longer references the pinned manifest digest"
	for _, tc := range []struct {
		name      string
		tag       string
		pin       ocispec.Descriptor
		tagDigest string
	}{
		{name: "pin listed in tag index", tag: "index", pin: child},
		{name: "tag resolves to pin", tag: "direct", pin: direct},
		{name: "tag index no longer lists pin", tag: "index", pin: moved, tagDigest: index.Digest.String()},
		{name: "tag resolves to another manifest", tag: "direct", pin: moved, tagDigest: direct.Digest.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := &syncWriter{}
			l, err := logger.New(logger.Config{Level: logger.Info, Format: logger.FormatJSON, Destination: out})
			require.NoError(t, err)
			ref, err := transform.ParseImageRef(fmt.Sprintf("%s/fixtures/drift:%s", upstream, tc.tag))
			require.NoError(t, err)

			_, err = Pull(logger.WithContext(ctx, l), []ImageRequest{{Image: ref, ManifestDigest: tc.pin.Digest.String()}}, t.TempDir(), PullOptions{
				Arch:           "amd64",
				CacheDirectory: t.TempDir(),
			})
			require.NoError(t, err)
			if tc.tagDigest == "" {
				require.NotContains(t, out.String(), warning)
				return
			}
			require.Contains(t, out.String(), warning)
			require.Contains(t, out.String(), tc.tagDigest)
		})
	}
}

func TestPullInvalidCache(t *testing.T) {
	// pulling an image with an invalid layer in the cache should still pull the image
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	repo := testutil.NewRepo(t, upstream+"/fixtures/cache")
	layer := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageLayer, testutil.RandomBytes(t, 128))
	config := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageConfig, []byte(`{"architecture":"amd64"}`))
	manifest := testutil.PushManifest(ctx, t, repo, config, []ocispec.Descriptor{layer})
	require.NoError(t, repo.Tag(ctx, manifest, "v1"))

	ref, err := transform.ParseImageRef(fmt.Sprintf("%s/fixtures/cache@%s", upstream, manifest.Digest))
	require.NoError(t, err)

	destDir := t.TempDir()
	cacheDir := t.TempDir()
	require.NoError(t, os.MkdirAll(cacheDir, 0o777))

	correctLayerSha := layer.Digest.Hex()
	invalidLayerPath := filepath.Join(cacheDir, fmt.Sprintf("sha256:%s", correctLayerSha))
	require.NoError(t, os.WriteFile(invalidLayerPath, []byte("this mimics a corrupted file"), 0o777))

	_, err = Pull(ctx, []ImageRequest{{Image: ref}}, destDir, PullOptions{
		CacheDirectory: cacheDir,
		Arch:           "amd64",
		PlainHTTP:      true,
	})
	require.NoError(t, err)

	pulledLayerPath := filepath.Join(destDir, "blobs", "sha256", correctLayerSha)
	pulledLayer, err := os.ReadFile(pulledLayerPath)
	require.NoError(t, err)
	pulledLayerSha := sha256.Sum256(pulledLayer)
	require.Equal(t, correctLayerSha, fmt.Sprintf("%x", pulledLayerSha))
}
