// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci_test contains tests for interacting with Zarf packages stored in OCI registries.
package zoci_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
	_ "modernc.org/sqlite"
)

func TestNewRemoteReusesCachedLayers(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo := testutil.NewRepo(t, address+"/packages")
	layer := []byte("package layer")
	layerDesc := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeImageLayer, layer)
	manifest := testutil.PushSinglePlatformImageWithLayer(ctx, t, repo, "amd64", layerDesc)
	ref := testutil.OCIReference(t, address, "packages", "untagged", manifest.Digest.String())

	cacheDir := t.TempDir()
	remote, err := zoci.NewRemote(ctx, ref, ocispec.Platform{}, zoci.RemoteClientOptions{
		CachePath:     cacheDir,
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
	})
	require.NoError(t, err)
	root, err := remote.ResolveRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, manifest.Digest, root.Digest)
	// Use an unreachable registry to verify that the second remote reads the
	// layer from the same cache directory.
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("registry unavailable")
	}}
	offline, err := zoci.NewRemote(ctx, ref, ocispec.Platform{}, zoci.RemoteClientOptions{
		CachePath: cacheDir,
		Transport: transport,
	})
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

func TestPullPackageTransfersSharedAttachmentOnce(t *testing.T) {
	ctx := testutil.TestContext(t)
	ref := testutil.OCIReference(t, testutil.SetupInMemoryRegistryDynamic(ctx, t), "package", "", "")
	repo := testutil.NewRepo(t, ref.String())
	contents := []byte("identical attachment contents")
	firstName := "attachments/first.txt"
	secondName := "attachments/second.txt"
	first := testutil.PushBlob(ctx, t, repo, layout.AttachmentLayerMediaTypeBlob, contents)
	second := first
	first.Annotations = map[string]string{ocispec.AnnotationTitle: firstName}
	second.Annotations = map[string]string{ocispec.AnnotationTitle: secondName}
	config := testutil.PushBlob(ctx, t, repo, ocispec.MediaTypeEmptyJSON, []byte("{}"))
	manifest := testutil.PushManifest(ctx, t, repo, config, []ocispec.Descriptor{first, second})

	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: ref.Registry()})
	blobPath := "/v2/" + ref.Repository() + "/blobs/" + first.Digest.String()
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == blobPath {
			gets.Add(1)
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	ref = testutil.OCIReference(t, server.Listener.Addr().String(), ref.Repository(), ref.Tag(), ref.Digest())
	// A cache could hide the second GET even when both files are copied independently.
	orasRemote, err := oci.NewRemote(ctx, ref, ocispec.Platform{}, oci.RemoteOptions{PlainHTTP: true})
	require.NoError(t, err)
	remote := &zoci.Remote{Remote: orasRemote}

	assertContents := func(t *testing.T, dir, name string, expected []byte) {
		t.Helper()
		actual, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		require.NoError(t, err)
		require.Equal(t, expected, actual)
	}
	t.Run("both names share one transfer", func(t *testing.T) {
		dir := t.TempDir()
		secondPath := filepath.Join(dir, filepath.FromSlash(secondName))
		require.NoError(t, os.MkdirAll(filepath.Dir(secondPath), 0o700))
		require.NoError(t, os.WriteFile(secondPath, []byte("stale attachment"), 0o600))
		gets.Store(0)
		layers, err := remote.PullPackage(ctx, manifest, dir, 2, first, second)
		require.NoError(t, err)
		require.Equal(t, []ocispec.Descriptor{first, second}, layers)
		require.EqualValues(t, 1, gets.Load())
		assertContents(t, dir, firstName, contents)
		assertContents(t, dir, secondName, contents)
	})
	t.Run("only the selected name is written", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "package")
		gets.Store(0)
		_, err := remote.PullPackage(ctx, manifest, dir, 2, second)
		require.NoError(t, err)
		require.EqualValues(t, 1, gets.Load())
		require.NoFileExists(t, filepath.Join(dir, filepath.FromSlash(firstName)))
		assertContents(t, dir, secondName, contents)
	})
	t.Run("updating one of two paths with shared content preserves the other", func(t *testing.T) {
		dir := t.TempDir()
		_, err := remote.PullPackage(ctx, manifest, dir, 2, first, second)
		require.NoError(t, err)

		updatedContents := []byte("updated first attachment")
		updated := testutil.PushBlob(ctx, t, repo, layout.AttachmentLayerMediaTypeBlob, updatedContents)
		updated.Annotations = first.Annotations
		updatedManifest := testutil.PushManifest(ctx, t, repo, config, []ocispec.Descriptor{updated, second})
		_, err = remote.PullPackage(ctx, updatedManifest, dir, 2, updated)
		require.NoError(t, err)
		assertContents(t, dir, firstName, updatedContents)
		assertContents(t, dir, secondName, contents)
	})
	t.Run("a missing alias in the manifest is rejected before transfer", func(t *testing.T) {
		unlisted := first
		unlisted.Annotations = map[string]string{ocispec.AnnotationTitle: "attachments/unlisted.txt"}
		gets.Store(0)
		_, err := remote.PullPackage(ctx, manifest, t.TempDir(), 2, first, unlisted)
		require.ErrorContains(t, err, "is missing from manifest")
		require.Zero(t, gets.Load())
	})
}

func createRegistry(ctx context.Context, t *testing.T) ref.Namespace {
	t.Helper()
	return testutil.OCINamespace(t, testutil.SetupInMemoryRegistryDynamic(ctx, t), "my-namespace")
}

// publishAndConnect creates a package from srcPath, publishes it to a fresh registry,
// and returns a connected Remote along with the loaded PackageLayout.
func publishAndConnect(ctx context.Context, t *testing.T, srcPath string) (*zoci.Remote, *layout.PackageLayout) {
	t.Helper()
	registryRef := createRegistry(ctx, t)
	tmpdir := t.TempDir()

	packagePath, err := packager.Create(ctx, srcPath, tmpdir, packager.CreateOptions{
		OCIConcurrency: 3,
		CachePath:      tmpdir,
	})
	require.NoError(t, err)

	pkgLayout, err := layout.LoadFromTar(ctx, packagePath, layout.PackageLayoutOptions{})
	require.NoError(t, err)

	published, err := packager.PublishPackageToRegistry(ctx, pkgLayout, registryRef, packager.PublishPackageOptions{
		RemoteOptions:  types.RemoteOptions{PlainHTTP: true},
		OCIConcurrency: 3,
	})
	require.NoError(t, err)
	t.Cleanup(func() { os.Remove(pkgLayout.Definition().Metadata.Name) }) //nolint:errcheck

	platform := zoci.PlatformForArch(pkgLayout.Definition().Build.Architecture)
	remote, err := zoci.NewRemote(ctx, published.Reference, platform, zoci.RemoteClientOptions{
		CachePath:     tmpdir,
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
	})
	require.NoError(t, err)

	return remote, pkgLayout
}

func TestAllLayersRespectsRequestedComponents(t *testing.T) {
	ctx := testutil.TestContext(t)
	remote, _ := publishAndConnect(ctx, t, "../testdata/multi-component")

	alpineOnly := []api.Component{{Name: "alpine"}}

	fullSelection := zoci.AllLayerSelection()
	allLayersFull, err := remote.AssembleLayers(ctx, fullSelection)
	require.NoError(t, err)
	require.Len(t, allLayersFull, 4)

	emptySelection := zoci.AllLayerSelection()
	emptySelection.RequestedComponents = []api.Component{}
	noComponentLayers, err := remote.AssembleLayers(ctx, emptySelection)
	require.NoError(t, err)
	require.Len(t, noComponentLayers, 2)

	subsetSelection := zoci.AllLayerSelection()
	subsetSelection.RequestedComponents = alpineOnly
	allLayersSubset, err := remote.AssembleLayers(ctx, subsetSelection)
	require.NoError(t, err)
	require.Len(t, allLayersSubset, 3)
}

// writeVirtualPackageDef writes a minimal zarf package definition that references imageRef.
func writeVirtualPackageDef(t *testing.T, imageRef string) string {
	t.Helper()
	dir := t.TempDir()
	zarfYAML := fmt.Sprintf(`kind: ZarfPackageConfig
metadata:
  name: assemble-layers-test
  version: 0.0.1
  architecture: amd64
documentation:
  readme: README.md
components:
  - name: alpine
    required: true
    manifests:
      - name: alpine
        namespace: test
        files:
          - pod.yaml
    images:
      - %s
`, imageRef)
	pod := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: test-pod
spec:
  containers:
    - name: test
      image: %s
`, imageRef)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(zarfYAML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pod.yaml"), []byte(pod), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644))
	return dir
}

type virtualImage struct {
	layer    ocispec.Descriptor
	config   ocispec.Descriptor
	manifest ocispec.Descriptor
}

type virtualPackage struct {
	registryAddr string
	packagePath  string
	image        virtualImage
}

// publishPackage loads a package from packagePath, publishes it to upstream/zarf-packages,
// and returns a connected Remote plus the package's components.
func publishPackage(ctx context.Context, t *testing.T, packagePath, upstream string) (*zoci.Remote, []api.Component) {
	t.Helper()
	pkgLayout, err := layout.LoadFromTar(ctx, packagePath, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { os.Remove(pkgLayout.Definition().Metadata.Name) }) //nolint:errcheck

	dstRef := testutil.OCINamespace(t, upstream, "zarf-packages")
	published, err := packager.PublishPackageToRegistry(ctx, pkgLayout, dstRef, packager.PublishPackageOptions{
		RemoteOptions:  types.RemoteOptions{PlainHTTP: true},
		OCIConcurrency: 3,
	})
	require.NoError(t, err)

	platform := zoci.PlatformForArch(pkgLayout.Definition().Build.Architecture)
	r, err := zoci.NewRemote(ctx, published.Reference, platform, zoci.RemoteClientOptions{
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
	})
	require.NoError(t, err)
	return r, pkgLayout.Definition().Components
}

// buildVirtualPackage pushes a virtual image to a fresh in-memory registry and builds a zarf
// package referencing it.
func buildVirtualPackage(ctx context.Context, t *testing.T) virtualPackage {
	t.Helper()
	upstreamAddr := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	imageRepo := testutil.NewRepo(t, upstreamAddr+"/fixtures/test-image")
	layerDesc := testutil.PushBlob(ctx, t, imageRepo, ocispec.MediaTypeImageLayer, testutil.RandomBytes(t, 256))
	configDesc := testutil.PushBlob(ctx, t, imageRepo, ocispec.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`))
	manifestDesc := testutil.PushManifest(ctx, t, imageRepo, configDesc, []ocispec.Descriptor{layerDesc})
	require.NoError(t, imageRepo.Tag(ctx, manifestDesc, "test"))
	imageRef := fmt.Sprintf("%s/fixtures/test-image:test", upstreamAddr)

	packagePath := createVirtualPackage(ctx, t, imageRef)
	return virtualPackage{
		registryAddr: upstreamAddr,
		packagePath:  packagePath,
		image: virtualImage{
			layer:    layerDesc,
			config:   configDesc,
			manifest: manifestDesc,
		},
	}
}

// createVirtualPackage creates a package with an in memory zarf yaml and a single virtual image for the provided ref
func createVirtualPackage(ctx context.Context, t *testing.T, imageRef string) string {
	t.Helper()
	pkgDefDir := writeVirtualPackageDef(t, imageRef)
	tmpdir := t.TempDir()
	packagePath, err := packager.Create(ctx, pkgDefDir, tmpdir, packager.CreateOptions{
		OCIConcurrency: 3,
		CachePath:      tmpdir,
		RemoteOptions:  types.RemoteOptions{PlainHTTP: true},
		SkipSBOM:       true,
	})
	require.NoError(t, err)
	return packagePath
}

func TestAssembleLayers(t *testing.T) {
	ctx := testutil.TestContext(t)
	pkg := buildVirtualPackage(ctx, t)
	remote, components := publishPackage(ctx, t, pkg.packagePath, pkg.registryAddr)

	tests := []struct {
		name        string
		selection   zoci.LayerSelection
		expectedLen int
	}{
		{
			name:        "all layers",
			selection:   zoci.AllLayerSelection(),
			expectedLen: 9,
		},
		{
			name:        "image layers",
			selection:   zoci.LayerSelection{IncludeImages: true},
			expectedLen: 7,
		},
		{
			name:        "component layers",
			selection:   zoci.LayerSelection{IncludeComponents: true},
			expectedLen: 3,
		},
		{
			name:        "attachment layers",
			selection:   zoci.LayerSelection{Attachments: &zoci.AttachmentSelection{}},
			expectedLen: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selection := tt.selection
			layers, err := remote.AssembleLayers(ctx, selection)
			require.NoError(t, err)
			require.Len(t, layers, tt.expectedLen)
		})
	}

	// Verify image-walking logic against known digests instead of upstream-drifting ones.
	imageLayers, err := remote.AssembleLayers(ctx, zoci.LayerSelection{
		RequestedComponents: components,
		IncludeImages:       true,
	})
	require.NoError(t, err)
	digests := map[string]struct{}{}
	for _, l := range imageLayers {
		digests[l.Digest.String()] = struct{}{}
	}
	require.Contains(t, digests, pkg.image.manifest.Digest.String(), "image manifest blob present")
	require.Contains(t, digests, pkg.image.config.Digest.String(), "image config blob present")
	require.Contains(t, digests, pkg.image.layer.Digest.String(), "image layer blob present")
}

func TestAllPublishedLayersArePulled(t *testing.T) {
	ctx := testutil.TestContext(t)

	dir := t.TempDir()
	zarfYAML := `kind: ZarfPackageConfig
metadata:
  name: all-layers-test
  version: 0.0.1
  architecture: amd64
values:
  files:
    - values.yaml
  schema: values.schema.json
documentation:
  readme: README.md
components:
  - name: with-file
    required: true
    files:
      - source: data.txt
        target: data.txt
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(zarfYAML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data.txt"), []byte("hello\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "values.yaml"), []byte("foo: bar\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "values.schema.json"), []byte(`{"type":"object"}`), 0o644))

	tmpdir := t.TempDir()
	signOpts := signing.DefaultSignBlobOptions()
	signOpts.Key = "../testdata/cosign.key"
	packagePath, err := packager.Create(ctx, dir, tmpdir, packager.CreateOptions{
		CachePath:       tmpdir,
		SignBlobOptions: &signOpts,
	})
	require.NoError(t, err)

	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	remote, _ := publishPackage(ctx, t, packagePath, upstream)

	// Verify that for each entry on the manifest there is an associated layer pulled by remote.AssembleLayers
	rootDesc, root, err := remote.FetchRootSnapshot(ctx)
	require.NoError(t, err)

	selection := zoci.AllLayerSelection()
	pulled, err := remote.AssembleLayers(ctx, selection)
	require.NoError(t, err)
	pulledDigests := map[string]struct{}{}
	for _, l := range pulled {
		pulledDigests[l.Digest.String()] = struct{}{}
	}

	for _, published := range root.Layers {
		_, ok := pulledDigests[published.Digest.String()]
		require.True(t, ok, "published layer %q (%s) is not pulled by AssembleLayers", published.Annotations[ocispec.AnnotationTitle], published.Digest)
	}

	var logs bytes.Buffer
	pullCtx := logger.WithContext(ctx, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	destination := t.TempDir()
	_, err = remote.PullPackage(pullCtx, rootDesc, destination, 2, pulled...)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(destination, layout.ZarfYAML))
	require.Contains(t, logs.String(), "operation successful")
	require.Contains(t, logs.String(), "finished pulling package layers")
}

func buildAndPublishPackage(ctx context.Context, t *testing.T, imageRef, upstream string) *zoci.Remote {
	t.Helper()
	packagePath := createVirtualPackage(ctx, t, imageRef)
	r, _ := publishPackage(ctx, t, packagePath, upstream)
	return r
}

// expectedLayerPaths walks the OCI graph rooted at rootDigest in repo and returns every blob path that LayersFromImages should emit.
func expectedLayerPaths(ctx context.Context, t *testing.T, repo *remote.Repository, rootDigest string) []string {
	t.Helper()
	blobDir := path.Join(layout.ImagesDir, "blobs", "sha256")
	paths := []string{
		path.Join(layout.ImagesDir, "index.json"),
		path.Join(layout.ImagesDir, "oci-layout"),
	}
	var walk func(d string)
	walk = func(d string) {
		paths = append(paths, path.Join(blobDir, strings.TrimPrefix(d, "sha256:")))
		desc, body, err := oras.FetchBytes(ctx, repo, d, oras.DefaultFetchBytesOptions)
		require.NoError(t, err)
		if images.IsIndex(desc.MediaType) {
			var idx ocispec.Index
			require.NoError(t, json.Unmarshal(body, &idx))
			for _, c := range idx.Manifests {
				walk(c.Digest.String())
			}
			return
		}
		var m ocispec.Manifest
		require.NoError(t, json.Unmarshal(body, &m))
		paths = append(paths, path.Join(blobDir, m.Config.Digest.Encoded()))
		for _, l := range m.Layers {
			paths = append(paths, path.Join(blobDir, l.Digest.Encoded()))
		}
	}
	walk(rootDigest)
	return paths
}

func pathsFromLayers(layers []ocispec.Descriptor) []string {
	out := make([]string, 0, len(layers))
	for _, l := range layers {
		out = append(out, l.Annotations[ocispec.AnnotationTitle])
	}
	return out
}

func requireNoDuplicatePaths(t *testing.T, paths []string) {
	t.Helper()
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		_, dup := seen[p]
		require.False(t, dup, "duplicate layer path in result: %s", p)
		seen[p] = struct{}{}
	}
}

func TestLayersFromImages_SingleArch(t *testing.T) {
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	digest := testutil.PushImage(ctx, t, upstream+"/fixtures/single", "test")
	imageRef := fmt.Sprintf("%s/fixtures/single:test@%s", upstream, digest)

	r := buildAndPublishPackage(ctx, t, imageRef, upstream)
	layers, err := r.LayersFromImages(ctx, map[string]bool{imageRef: true})
	require.NoError(t, err)

	expected := expectedLayerPaths(ctx, t, testutil.NewRepo(t, upstream+"/fixtures/single"), digest)
	actual := pathsFromLayers(layers)
	require.ElementsMatch(t, expected, actual)
	requireNoDuplicatePaths(t, actual)
}

func TestLayersFromImages_MultiArch(t *testing.T) {
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	platforms := []ocispec.Platform{
		{OS: "linux", Architecture: "amd64"},
		{OS: "linux", Architecture: "arm64"},
	}
	digest := testutil.PushMultiArchIndex(ctx, t, upstream+"/fixtures/multi", "test", platforms)
	imageRef := fmt.Sprintf("%s/fixtures/multi:test@%s", upstream, digest)

	r := buildAndPublishPackage(ctx, t, imageRef, upstream)
	layers, err := r.LayersFromImages(ctx, map[string]bool{imageRef: true})
	require.NoError(t, err)

	expected := expectedLayerPaths(ctx, t, testutil.NewRepo(t, upstream+"/fixtures/multi"), digest)
	actual := pathsFromLayers(layers)
	require.ElementsMatch(t, expected, actual)
	requireNoDuplicatePaths(t, actual)
}

func TestLayersFromImages_NestedIndex(t *testing.T) {
	ctx := testutil.TestContext(t)
	upstream := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	platforms := []ocispec.Platform{
		{OS: "linux", Architecture: "amd64"},
		{OS: "linux", Architecture: "arm64"},
	}
	digest := testutil.PushNestedIndex(ctx, t, upstream+"/fixtures/nested", "test", platforms)
	imageRef := fmt.Sprintf("%s/fixtures/nested:test@%s", upstream, digest)

	r := buildAndPublishPackage(ctx, t, imageRef, upstream)
	layers, err := r.LayersFromImages(ctx, map[string]bool{imageRef: true})
	require.NoError(t, err)

	expected := expectedLayerPaths(ctx, t, testutil.NewRepo(t, upstream+"/fixtures/nested"), digest)
	actual := pathsFromLayers(layers)
	require.ElementsMatch(t, expected, actual)
	requireNoDuplicatePaths(t, actual)
}
