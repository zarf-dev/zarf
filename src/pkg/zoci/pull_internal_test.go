// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"os"
	"path/filepath"
	"testing"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
)

func TestRestoreDuplicateLayers(t *testing.T) {
	t.Parallel()

	destination := t.TempDir()
	originalTitle := "attachments/secrets.md"
	duplicateTitle := "attachments/secrets-copy.md"
	contents := []byte("same documentation")
	originalPath := filepath.Join(destination, filepath.FromSlash(originalTitle))
	require.NoError(t, os.MkdirAll(filepath.Dir(originalPath), 0o700))
	require.NoError(t, os.WriteFile(originalPath, contents, 0o600))

	digest := godigest.FromBytes(contents)
	layers := []ocispec.Descriptor{
		{Digest: digest, Size: int64(len(contents)), Annotations: map[string]string{ocispec.AnnotationTitle: duplicateTitle}},
		{Digest: digest, Size: int64(len(contents)), Annotations: map[string]string{ocispec.AnnotationTitle: originalTitle}},
	}

	require.NoError(t, restoreDuplicateLayers(destination, layers))
	duplicateContents, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(duplicateTitle)))
	require.NoError(t, err)
	require.Equal(t, contents, duplicateContents)
}

func TestReconstructChunkedFilesWithDuplicateDigest(t *testing.T) {
	t.Parallel()

	destination := t.TempDir()
	logicalPath := "components/demo.tar"
	contents := []byte("abc")
	digest := godigest.FromBytes(contents)
	layers := []ocispec.Descriptor{
		chunkDescriptorForPullTest("components/demo.tar.chunk-0", logicalPath, "0", "6", digest, 3),
		chunkDescriptorForPullTest("components/demo.tar.chunk-3", logicalPath, "3", "6", digest, 3),
	}

	firstChunkPath := filepath.Join(destination, filepath.FromSlash(layers[0].Annotations[ocispec.AnnotationTitle]))
	require.NoError(t, os.MkdirAll(filepath.Dir(firstChunkPath), 0o700))
	require.NoError(t, os.WriteFile(firstChunkPath, contents, 0o600))

	files, err := chunkedFilesFromLayers(layers)
	require.NoError(t, err)
	require.NoError(t, restoreDuplicateLayers(destination, layers))
	require.NoError(t, reconstructChunkedFiles(destination, files))
	require.NoError(t, removeChunkLayers(destination, files))

	reconstructed, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(logicalPath)))
	require.NoError(t, err)
	require.Equal(t, []byte("abcabc"), reconstructed)
	for _, layer := range layers {
		require.NoFileExists(t, filepath.Join(destination, filepath.FromSlash(layer.Annotations[ocispec.AnnotationTitle])))
	}
}

func TestLayersFromComponentsSelectsEveryChunk(t *testing.T) {
	t.Parallel()

	layers := []ocispec.Descriptor{
		chunkDescriptorForPullTest("components/demo.tar.chunk-0", "components/demo.tar", "0", "6", godigest.FromString("first"), 3),
		chunkDescriptorForPullTest("components/demo.tar.chunk-3", "components/demo.tar", "3", "6", godigest.FromString("second"), 3),
	}
	root := &oci.Manifest{Manifest: ocispec.Manifest{
		Annotations: map[string]string{oci.ZarfChunkedManifestAnnotation: oci.ZarfChunkedManifestVersion},
		Layers:      layers,
	}}
	pkg := api.Package{Components: []api.Component{{Name: "demo"}, {Name: "other"}}}

	selected, _, err := LayersFromComponents(root, pkg, []api.Component{{Name: "demo"}})
	require.NoError(t, err)
	require.Equal(t, layers, selected)
}

func TestPushPackageRejectsRegistryDerivedLayoutWithMaxLayerSize(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, layout.Checksums), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, layout.ZarfYAML), []byte("kind: ZarfPackageConfig\nmetadata:\n  name: test\n  version: 1.0.0\n  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n"), 0o600))
	pkgLayout, err := layout.LoadFromDir(t.Context(), dir, layout.PackageLayoutOptions{VerificationStrategy: layout.VerifyNever})
	require.NoError(t, err)
	pkgLayout.SetRegistryDigest("sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")

	_, err = (&Remote{}).PushPackage(t.Context(), pkgLayout, PublishOptions{MaxLayerSizeMB: 1})
	require.ErrorContains(t, err, "not pushable")
	require.False(t, pkgLayout.IsPushable())
}

func TestCopyPackageRejectsMaxLayerSize(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, CopyPackage(t.Context(), nil, nil, PublishOptions{MaxLayerSizeMB: 1}), "OCI-to-OCI")
}

func TestEnsureChunkLayersAbsentRejectsPreexistingFile(t *testing.T) {
	t.Parallel()

	destination := t.TempDir()
	layer := chunkDescriptorForPullTest("components/demo.tar.chunk-0", "components/demo.tar", "0", "3", godigest.FromString("chunk"), 3)
	files, err := chunkedFilesFromLayers([]ocispec.Descriptor{layer})
	require.NoError(t, err)
	chunkPath := filepath.Join(destination, filepath.FromSlash(layer.Annotations[ocispec.AnnotationTitle]))
	require.NoError(t, os.MkdirAll(filepath.Dir(chunkPath), 0o700))
	require.NoError(t, os.WriteFile(chunkPath, []byte("keep"), 0o600))

	require.ErrorContains(t, ensureChunkLayersAbsent(destination, files), "already exists")
	require.FileExists(t, chunkPath)
}

func TestChunkedFilesFromLayersRejectsIncompleteTopology(t *testing.T) {
	t.Parallel()

	layer := chunkDescriptorForPullTest(
		"components/demo.tar.chunk-0",
		"components/demo.tar",
		"0",
		"6",
		godigest.FromString("chunk"),
		3,
	)
	_, err := chunkedFilesFromLayers([]ocispec.Descriptor{layer})
	require.ErrorContains(t, err, "end at 3 instead of total size 6")
}

func chunkDescriptorForPullTest(title, logicalPath, offset, totalSize string, digest godigest.Digest, size int64) ocispec.Descriptor {
	return ocispec.Descriptor{
		MediaType: oci.ZarfChunkLayerMediaType,
		Digest:    digest,
		Size:      size,
		Annotations: map[string]string{
			ocispec.AnnotationTitle:          title,
			oci.ZarfChunkPathAnnotation:      logicalPath,
			oci.ZarfChunkOffsetAnnotation:    offset,
			oci.ZarfChunkTotalSizeAnnotation: totalSize,
		},
	}
}
