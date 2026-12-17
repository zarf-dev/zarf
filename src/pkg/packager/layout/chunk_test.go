// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package layout

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/stretchr/testify/require"
)

const oneMiB = 1024 * 1024

// newChunkTestLayout returns a layout with a component archive and an attachment-like file of the given contents.
func newChunkTestLayout(t *testing.T, component, other []byte) *PackageLayout {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ComponentsDir), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ComponentsDir, "demo.tar"), component, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "other.tar"), other, 0o600))
	checksums := godigest.FromBytes(component).Encoded() + " " + ComponentsDir + "/demo.tar\n" +
		godigest.FromBytes(other).Encoded() + " other.tar\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte(checksums), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte("apiVersion: zarf.dev/v1alpha1\nkind: ZarfPackageConfig\nmetadata:\n  name: test-pkg\n  version: 1.0.0\n"), 0o600))
	pkgLayout := &PackageLayout{dirPath: dir}
	require.NoError(t, pkgLayout.computeManifest(t.Context()))
	return pkgLayout
}

func publishedManifest(t *testing.T, source OCIPublishSource) *ocispec.Manifest {
	t.Helper()
	data, err := content.FetchAll(t.Context(), source, source.Root)
	require.NoError(t, err)
	var manifest ocispec.Manifest
	require.NoError(t, json.Unmarshal(data, &manifest))
	return &manifest
}

func TestOCIContentForPublish_MaxLayerSize(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		size       int
		wantChunks int
	}{
		{name: "below max layer size", size: oneMiB - 1},
		{name: "equal to max layer size", size: oneMiB},
		{name: "above max layer size", size: 2*oneMiB + 17, wantChunks: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Repeated content makes whole chunks share a digest, which chunk titles must keep distinct.
			component := bytes.Repeat([]byte("z"), tc.size)
			other := bytes.Repeat([]byte("o"), 2*oneMiB)
			pkgLayout := newChunkTestLayout(t, component, other)
			unchunkedDigest := pkgLayout.Digest()

			unchunked, err := pkgLayout.OCIContentForPublish(t.Context(), 0)
			require.NoError(t, err)
			require.Equal(t, unchunkedDigest, unchunked.Root.Digest.String())

			source, err := pkgLayout.OCIContentForPublish(t.Context(), 1)
			require.NoError(t, err)
			require.Equal(t, unchunkedDigest, pkgLayout.Digest(), "publishing must not change the layout")

			manifest := publishedManifest(t, source)
			files, err := IndexPackageFiles(manifest)
			require.NoError(t, err)
			otherFile, found := files.Find("other.tar")
			require.True(t, found)
			require.False(t, otherFile.Chunked(), "only component archives are split")

			componentFile, found := files.Find(ComponentsDir + "/demo.tar")
			require.True(t, found)
			if tc.wantChunks == 0 {
				require.False(t, componentFile.Chunked())
				require.Equal(t, unchunkedDigest, source.Root.Digest.String())
				return
			}
			require.True(t, componentFile.Chunked())
			require.Len(t, componentFile.Layers, tc.wantChunks)
			require.Equal(t, godigest.FromBytes(component), componentFile.Digest)
			for i, chunk := range componentFile.Layers {
				require.Equal(t, strconv.Itoa(i*oneMiB), chunk.Annotations[ChunkOffsetAnnotation])
				require.LessOrEqual(t, chunk.Size, int64(oneMiB))
			}

			var assembled bytes.Buffer
			require.NoError(t, AssembleChunks(&assembled, componentFile, func(chunk ocispec.Descriptor) (io.ReadCloser, error) {
				return source.Fetch(t.Context(), chunk)
			}))
			require.Equal(t, component, assembled.Bytes())

			repeated, err := pkgLayout.OCIContentForPublish(t.Context(), 1)
			require.NoError(t, err)
			require.Equal(t, source.Root, repeated.Root, "splitting must be deterministic")
		})
	}
}

func TestOCIContentForPublish_RejectsChangedComponentArchive(t *testing.T) {
	t.Parallel()
	original := bytes.Repeat([]byte("a"), oneMiB+1)
	pkgLayout := newChunkTestLayout(t, original, nil)
	require.NoError(t, os.WriteFile(filepath.Join(pkgLayout.dirPath, ComponentsDir, "demo.tar"), bytes.Repeat([]byte("b"), len(original)), 0o600))
	_, err := pkgLayout.OCIContentForPublish(t.Context(), 1)
	require.ErrorContains(t, err, "changed after it was checksummed")
}

func TestOCIContentForPublish_RejectsInvalidInput(t *testing.T) {
	t.Parallel()
	pkgLayout := newChunkTestLayout(t, []byte("component"), nil)
	_, err := pkgLayout.OCIContentForPublish(t.Context(), -1)
	require.ErrorContains(t, err, "max layer size cannot be negative")

	pkgLayout.SetRegistryDigest("sha256:" + godigest.FromString("registry").Encoded())
	_, err = pkgLayout.OCIContentForPublish(context.Background(), 1)
	require.ErrorContains(t, err, "not pushable")
}

// testChunks splits data into chunk layers of size bytes for the package file at path.
func testChunks(path string, data []byte, size int) []ocispec.Descriptor {
	var chunks []ocispec.Descriptor
	for offset := 0; offset < len(data); offset += size {
		part := data[offset:min(offset+size, len(data))]
		chunks = append(chunks, ocispec.Descriptor{
			MediaType: ZarfChunkLayerMediaType,
			Digest:    godigest.FromBytes(part),
			Size:      int64(len(part)),
			Annotations: map[string]string{
				ocispec.AnnotationTitle:   chunkTitle(path, int64(offset)),
				ChunkPathAnnotation:       path,
				ChunkOffsetAnnotation:     strconv.Itoa(offset),
				ChunkFileSizeAnnotation:   strconv.Itoa(len(data)),
				ChunkFileDigestAnnotation: godigest.FromBytes(data).String(),
			},
		})
	}
	return chunks
}

func TestChunkedFiles(t *testing.T) {
	t.Parallel()
	const path = ComponentsDir + "/demo.tar"
	data := []byte("0123456789")
	valid := testChunks(path, data, 4)

	// withChunk returns valid chunks with the chunk at index changed by change.
	withChunk := func(index int, change func(*ocispec.Descriptor)) []ocispec.Descriptor {
		layers := make([]ocispec.Descriptor, len(valid))
		for i, layer := range valid {
			layer.Annotations = maps.Clone(layer.Annotations)
			layers[i] = layer
		}
		change(&layers[index])
		return layers
	}

	t.Run("returns files in order", func(t *testing.T) {
		t.Parallel()
		reversed := []ocispec.Descriptor{valid[2], valid[0], valid[1]}
		files, err := ChunkedFiles(reversed)
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.Equal(t, PackageFile{Path: path, Digest: godigest.FromBytes(data), Size: int64(len(data)), Layers: valid}, files[0])
	})

	t.Run("ignores unchunked layers", func(t *testing.T) {
		t.Parallel()
		files, err := ChunkedFiles([]ocispec.Descriptor{{MediaType: ZarfLayerMediaTypeBlob, Annotations: map[string]string{ocispec.AnnotationTitle: ZarfYAML}}})
		require.NoError(t, err)
		require.Empty(t, files)
	})

	for _, tc := range []struct {
		name    string
		layers  []ocispec.Descriptor
		wantErr string
	}{
		{name: "missing chunk", layers: valid[:2], wantErr: "cover 8 bytes, expected 10"},
		{name: "gap", layers: []ocispec.Descriptor{valid[0], valid[2]}, wantErr: "not contiguous at offset 4"},
		{name: "duplicate chunk", layers: append([]ocispec.Descriptor{valid[0]}, valid...), wantErr: "multiple layers are titled"},
		{name: "unexpected title", layers: withChunk(1, func(d *ocispec.Descriptor) { d.Annotations[ocispec.AnnotationTitle] = "other" }), wantErr: "has title"},
		{name: "path escapes package", layers: withChunk(0, func(d *ocispec.Descriptor) { d.Annotations[ChunkPathAnnotation] = "../demo.tar" }), wantErr: "invalid file path"},
		{name: "invalid offset", layers: withChunk(0, func(d *ocispec.Descriptor) { d.Annotations[ChunkOffsetAnnotation] = "-1" }), wantErr: "invalid annotation"},
		{name: "conflicting file size", layers: withChunk(1, func(d *ocispec.Descriptor) { d.Annotations[ChunkFileSizeAnnotation] = "11" }), wantErr: "disagree"},
		{name: "conflicting file digest", layers: withChunk(1, func(d *ocispec.Descriptor) {
			d.Annotations[ChunkFileDigestAnnotation] = godigest.FromString("other").String()
		}), wantErr: "disagree"},
		{name: "invalid file digest", layers: withChunk(0, func(d *ocispec.Descriptor) { d.Annotations[ChunkFileDigestAnnotation] = "sha256:bad" }), wantErr: "invalid file digest"},
		{name: "empty chunk", layers: withChunk(0, func(d *ocispec.Descriptor) { d.Size = 0 }), wantErr: "invalid size"},
		{name: "stored as layer and chunks", layers: append([]ocispec.Descriptor{{
			MediaType: ZarfLayerMediaTypeBlob, Annotations: map[string]string{ocispec.AnnotationTitle: path},
		}}, valid...), wantErr: "stored as both a layer and chunks"},
		{name: "chunk annotations on another media type", layers: withChunk(0, func(d *ocispec.Descriptor) { d.MediaType = ZarfLayerMediaTypeBlob }), wantErr: "has chunk annotations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ChunkedFiles(tc.layers)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestAssembleChunks(t *testing.T) {
	t.Parallel()
	const path = ComponentsDir + "/demo.tar"
	data := []byte("0123456789")
	files, err := ChunkedFiles(testChunks(path, data, 4))
	require.NoError(t, err)
	file := files[0]

	open := func(contents map[string][]byte) func(ocispec.Descriptor) (io.ReadCloser, error) {
		return func(chunk ocispec.Descriptor) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(contents[chunk.Annotations[ocispec.AnnotationTitle]])), nil
		}
	}
	chunkContents := map[string][]byte{chunkTitle(path, 0): data[:4], chunkTitle(path, 4): data[4:8], chunkTitle(path, 8): data[8:]}

	var assembled bytes.Buffer
	require.NoError(t, AssembleChunks(&assembled, file, open(chunkContents)))
	require.Equal(t, data, assembled.Bytes())

	for _, tc := range []struct {
		name    string
		chunk   []byte
		wantErr string
	}{
		{name: "short chunk", chunk: []byte("456"), wantErr: "chunk has size 3, expected 4"},
		{name: "long chunk", chunk: []byte("45678"), wantErr: "chunk has size 5, expected 4"},
		{name: "corrupt chunk", chunk: []byte("xxxx"), wantErr: "has digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			contents := maps.Clone(chunkContents)
			contents[chunkTitle(path, 4)] = tc.chunk
			require.ErrorContains(t, AssembleChunks(io.Discard, file, open(contents)), tc.wantErr)
		})
	}
}
