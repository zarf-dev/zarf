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
	"testing"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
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

	// The index lists two linux/amd64 manifests; platform resolution selects the first.
	repo := testutil.NewRepo(t, upstream+"/fixtures/app")
	var children []ocispec.Descriptor
	for _, arch := range []string{"amd64", "amd64", "arm64"} {
		desc := testutil.PushSinglePlatformImage(ctx, t, repo, arch)
		desc.Platform = &ocispec.Platform{OS: "linux", Architecture: arch}
		children = append(children, desc)
	}
	first, second := children[0], children[1]
	index := testutil.PushIndex(ctx, t, repo, children)
	require.NoError(t, repo.Tag(ctx, index, "1.0"))

	ref, err := transform.ParseImageRef(upstream + "/fixtures/app:1.0")
	require.NoError(t, err)
	pull := func(requests ...ImageRequest) (string, error) {
		dst := t.TempDir()
		_, err := Pull(ctx, requests, dst, PullOptions{Arch: "amd64", CacheDirectory: t.TempDir()})
		return dst, err
	}

	t.Run("pinned request selects manifest instead of platform default", func(t *testing.T) {
		t.Parallel()
		dst, err := pull(ImageRequest{Image: ref}, ImageRequest{Image: ref, ManifestDigest: second.Digest.String()})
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
		require.Equal(t, []string{second.Digest.String()}, roots)
	})
	t.Run("index digest is rejected", func(t *testing.T) {
		t.Parallel()
		_, err := pull(ImageRequest{Image: ref, ManifestDigest: index.Digest.String()})
		require.ErrorContains(t, err, "does not identify an image manifest")
	})
	t.Run("conflicting pins are rejected", func(t *testing.T) {
		t.Parallel()
		_, err := pull(
			ImageRequest{Image: ref, ManifestDigest: first.Digest.String()},
			ImageRequest{Image: ref, ManifestDigest: second.Digest.String()},
		)
		require.ErrorContains(t, err, "conflicting manifest digests")
	})
}

func TestPull_ManifestDigestPinMustBeReferencedByTag(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	repo := testutil.NewRepo(t, upstream+"/fixtures/drift")
	child := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	child.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	index := testutil.PushIndex(ctx, t, repo, []ocispec.Descriptor{child})
	require.NoError(t, repo.Tag(ctx, index, "index"))
	nestedChild := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	nestedChild.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	nested := testutil.PushIndex(ctx, t, repo, []ocispec.Descriptor{testutil.PushIndex(ctx, t, repo, []ocispec.Descriptor{nestedChild})})
	require.NoError(t, repo.Tag(ctx, nested, "nested"))
	direct := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	require.NoError(t, repo.Tag(ctx, direct, "direct"))
	untagged := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")

	for _, tc := range []struct {
		name    string
		tag     string
		pin     ocispec.Descriptor
		wantErr string
	}{
		{name: "pin listed in tag index", tag: "index", pin: child},
		{name: "pin listed in nested index", tag: "nested", pin: nestedChild},
		{name: "tag resolves to pin", tag: "direct", pin: direct},
		{name: "tag index does not list pin", tag: "index", pin: untagged, wantErr: "does not reference pinned manifest " + untagged.Digest.String() + " (it resolves to " + index.Digest.String() + ")"},
		{name: "tag resolves to another manifest", tag: "direct", pin: untagged, wantErr: "(it resolves to " + direct.Digest.String() + ")"},
		{name: "tag does not exist", tag: "missing", pin: untagged, wantErr: "unable to resolve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ref, err := transform.ParseImageRef(fmt.Sprintf("%s/fixtures/drift:%s", upstream, tc.tag))
			require.NoError(t, err)
			_, err = Pull(ctx, []ImageRequest{{Image: ref, ManifestDigest: tc.pin.Digest.String()}}, t.TempDir(), PullOptions{
				Arch:           "amd64",
				CacheDirectory: t.TempDir(),
			})
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestPull_ManifestPlatformSelection(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	push := func(repo *remote.Repository, platform ocispec.Platform) ocispec.Descriptor {
		t.Helper()
		desc := testutil.PushSinglePlatformImage(ctx, t, repo, platform.Architecture)
		desc.Platform = &platform
		return desc
	}
	// Platform resolution would select arm/v7 because it is listed first.
	armRepo := testutil.NewRepo(t, upstream+"/fixtures/arm")
	armV7 := push(armRepo, ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v7"})
	armV6 := push(armRepo, ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v6"})
	amd64 := push(armRepo, ocispec.Platform{OS: "linux", Architecture: "amd64"})
	require.NoError(t, armRepo.Tag(ctx, testutil.PushIndex(ctx, t, armRepo, []ocispec.Descriptor{armV7, armV6, amd64}), "1.0"))
	// Platform resolution cannot see manifests below a nested index.
	nestedRepo := testutil.NewRepo(t, upstream+"/fixtures/nested")
	nestedAMD64 := push(nestedRepo, ocispec.Platform{OS: "linux", Architecture: "amd64"})
	nestedARM64 := push(nestedRepo, ocispec.Platform{OS: "linux", Architecture: "arm64"})
	inner := testutil.PushIndex(ctx, t, nestedRepo, []ocispec.Descriptor{nestedAMD64, nestedARM64})
	require.NoError(t, nestedRepo.Tag(ctx, testutil.PushIndex(ctx, t, nestedRepo, []ocispec.Descriptor{inner}), "1.0"))

	armRef, err := transform.ParseImageRef(upstream + "/fixtures/arm:1.0")
	require.NoError(t, err)
	nestedRef, err := transform.ParseImageRef(upstream + "/fixtures/nested:1.0")
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		arch     string
		requests []ImageRequest
		want     ocispec.Descriptor
		wantErr  string
	}{
		{
			name:     "declared variant selects a later index entry",
			arch:     "arm",
			requests: []ImageRequest{{Image: armRef, ManifestPlatform: "linux/arm/v6"}},
			want:     armV6,
		},
		{
			name:     "manifest below a nested index",
			arch:     "arm64",
			requests: []ImageRequest{{Image: nestedRef, ManifestPlatform: "linux/arm64"}},
			want:     nestedARM64,
		},
		{
			name:     "equivalent platform spellings do not conflict",
			arch:     "amd64",
			requests: []ImageRequest{{Image: armRef, ManifestPlatform: "linux/x86_64"}, {Image: armRef, ManifestPlatform: "linux/amd64"}},
			want:     amd64,
		},
		{
			name:     "manifest digest takes precedence over platform",
			arch:     "arm",
			requests: []ImageRequest{{Image: armRef, ManifestDigest: armV6.Digest.String(), ManifestPlatform: "linux/arm"}},
			want:     armV6,
		},
		{
			name:     "ambiguous platform",
			arch:     "arm",
			requests: []ImageRequest{{Image: armRef, ManifestPlatform: "linux/arm"}},
			wantErr:  "2 manifests in index",
		},
		{
			name:     "no matching manifest",
			arch:     "arm",
			requests: []ImageRequest{{Image: armRef, ManifestPlatform: "linux/arm/v5"}},
			wantErr:  "no manifest in index",
		},
		{
			name:     "conflicting platforms",
			arch:     "arm",
			requests: []ImageRequest{{Image: armRef, ManifestPlatform: "linux/arm/v6"}, {Image: armRef, ManifestPlatform: "linux/arm/v7"}},
			wantErr:  "conflicting manifest platforms",
		},
		{
			name:     "invalid platform",
			arch:     "amd64",
			requests: []ImageRequest{{Image: armRef, ManifestPlatform: "linux"}},
			wantErr:  "invalid manifest platform",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dst := t.TempDir()
			_, err := Pull(ctx, tc.requests, dst, PullOptions{Arch: tc.arch, CacheDirectory: t.TempDir()})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			b, err := os.ReadFile(filepath.Join(dst, "index.json"))
			require.NoError(t, err)
			var idx ocispec.Index
			require.NoError(t, json.Unmarshal(b, &idx))
			ref := tc.requests[0].Image.Reference
			var roots []string
			for _, desc := range idx.Manifests {
				if desc.Annotations[ocispec.AnnotationRefName] == ref {
					roots = append(roots, desc.Digest.String())
				}
			}
			require.Equal(t, []string{tc.want.Digest.String()}, roots)
			requireManifestBlobs(t, dst, tc.want.Digest.String())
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
