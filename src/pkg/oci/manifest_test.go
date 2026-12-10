// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"fmt"
	"strconv"
	"testing"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
)

func TestManifestLocate(t *testing.T) {
	t.Parallel()

	descriptor := ocispec.Descriptor{
		Digest:      godigest.FromString("resource"),
		Size:        1,
		Annotations: map[string]string{ocispec.AnnotationTitle: "sboms/images/resource.json"},
	}
	digestMatch := ocispec.Descriptor{
		Digest:      godigest.FromString("digest-match"),
		Size:        2,
		Annotations: map[string]string{ocispec.AnnotationTitle: "sboms/images/digest-match.json"},
	}
	titleBeforeDigest := ocispec.Descriptor{
		Digest:      godigest.FromString("title-before-digest"),
		Size:        3,
		Annotations: map[string]string{ocispec.AnnotationTitle: digestMatch.Digest.Encoded()},
	}
	manifest := &Manifest{Manifest: ocispec.Manifest{Layers: []ocispec.Descriptor{descriptor, titleBeforeDigest, digestMatch}}}

	require.Equal(t, descriptor, manifest.Locate("sboms/images/resource.json"))
	require.Equal(t, digestMatch, manifest.Locate(digestMatch.Digest.Encoded()))
	require.True(t, IsEmptyDescriptor(manifest.Locate("missing")))
}

func TestManifestIndexFiles(t *testing.T) {
	t.Parallel()

	legacy := ocispec.Descriptor{
		Digest:      godigest.FromString("legacy"),
		Size:        3,
		Annotations: map[string]string{ocispec.AnnotationTitle: "components/legacy.tar"},
	}
	chunkContent := []byte("same")
	chunkDigest := godigest.FromBytes(chunkContent)
	chunks := []ocispec.Descriptor{
		chunkDescriptorForTest("components/chunked.tar.chunk-4", "components/chunked.tar", 4, 8, chunkDigest, 4),
		chunkDescriptorForTest("components/chunked.tar.chunk-0", "components/chunked.tar", 0, 8, chunkDigest, 4),
	}
	manifest := &Manifest{Manifest: ocispec.Manifest{
		Annotations: map[string]string{ZarfChunkedManifestAnnotation: ZarfChunkedManifestVersion},
		Layers:      append([]ocispec.Descriptor{legacy}, chunks...),
	}}

	index, err := manifest.IndexFiles()
	require.NoError(t, err)
	legacyFile, err := index.Lookup("components/legacy.tar")
	require.NoError(t, err)
	require.False(t, legacyFile.Chunked)
	require.Equal(t, []ocispec.Descriptor{legacy}, legacyFile.Descriptors)

	chunkedFile, err := index.Lookup("components/chunked.tar")
	require.NoError(t, err)
	require.True(t, chunkedFile.Chunked)
	require.Equal(t, int64(8), chunkedFile.Size)
	require.Equal(t, int64(0), mustChunkOffset(t, chunkedFile.Descriptors[0]))
	require.Equal(t, int64(4), mustChunkOffset(t, chunkedFile.Descriptors[1]))
	require.Equal(t, chunkedFile.Descriptors[0].Digest, chunkedFile.Descriptors[1].Digest, "duplicate chunk digests are valid")

	missing, err := index.Lookup("components/missing.tar")
	require.NoError(t, err)
	require.Empty(t, missing.Descriptors)
}

func TestManifestChunkValidation(t *testing.T) {
	t.Parallel()

	valid := func() ocispec.Manifest {
		return ocispec.Manifest{
			Annotations: map[string]string{ZarfChunkedManifestAnnotation: ZarfChunkedManifestVersion},
			Layers: []ocispec.Descriptor{
				chunkDescriptorForTest("components/demo.tar.chunk-0", "components/demo.tar", 0, 4, godigest.FromString("first"), 2),
				chunkDescriptorForTest("components/demo.tar.chunk-2", "components/demo.tar", 2, 4, godigest.FromString("second"), 2),
			},
		}
	}

	tests := []struct {
		name    string
		mutate  func(*ocispec.Manifest)
		message string
	}{
		{name: "missing manifest annotation", mutate: func(m *ocispec.Manifest) { m.Annotations = nil }, message: "missing manifest annotation"},
		{name: "gap", mutate: func(m *ocispec.Manifest) {
			m.Layers[0].Annotations[ZarfChunkTotalSizeAnnotation] = "5"
			m.Layers[1].Annotations[ZarfChunkTotalSizeAnnotation] = "5"
			m.Layers[1].Annotations[ZarfChunkOffsetAnnotation] = "3"
		}, message: "gap"},
		{name: "overlap", mutate: func(m *ocispec.Manifest) { m.Layers[1].Annotations[ZarfChunkOffsetAnnotation] = "1" }, message: "overlap"},
		{name: "conflicting total size", mutate: func(m *ocispec.Manifest) { m.Layers[1].Annotations[ZarfChunkTotalSizeAnnotation] = "5" }, message: "conflicting total sizes"},
		{name: "missing tail", mutate: func(m *ocispec.Manifest) { m.Layers = m.Layers[:1] }, message: "end at"},
		{name: "invalid path", mutate: func(m *ocispec.Manifest) { m.Layers[0].Annotations[ZarfChunkPathAnnotation] = "../demo.tar" }, message: "invalid chunk path"},
		{name: "dot path", mutate: func(m *ocispec.Manifest) { m.Layers[0].Annotations[ZarfChunkPathAnnotation] = "." }, message: "invalid chunk path"},
		{name: "invalid offset", mutate: func(m *ocispec.Manifest) { m.Layers[0].Annotations[ZarfChunkOffsetAnnotation] = "nope" }, message: "invalid annotation"},
		{name: "conflicting duplicate digest sizes", mutate: func(m *ocispec.Manifest) {
			m.Layers[1].Digest = m.Layers[0].Digest
			m.Layers[1].Size = 1
		}, message: "conflicting sizes"},
		{name: "mixed representation", mutate: func(m *ocispec.Manifest) {
			m.Layers = append(m.Layers, ocispec.Descriptor{Digest: godigest.FromString("legacy"), Size: 4, Annotations: map[string]string{ocispec.AnnotationTitle: "components/demo.tar"}})
		}, message: "both chunked and unchunked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manifest := valid()
			tt.mutate(&manifest)
			_, err := (&Manifest{Manifest: manifest}).ChunkedFiles()
			require.ErrorContains(t, err, tt.message)
		})
	}
}

func chunkDescriptorForTest(title, logicalPath string, offset, totalSize int64, digest godigest.Digest, size int64) ocispec.Descriptor {
	return ocispec.Descriptor{
		MediaType: ZarfChunkLayerMediaType,
		Digest:    digest,
		Size:      size,
		Annotations: map[string]string{
			ocispec.AnnotationTitle:      title,
			ZarfChunkPathAnnotation:      logicalPath,
			ZarfChunkOffsetAnnotation:    fmt.Sprintf("%d", offset),
			ZarfChunkTotalSizeAnnotation: fmt.Sprintf("%d", totalSize),
		},
	}
}

func mustChunkOffset(t *testing.T, descriptor ocispec.Descriptor) int64 {
	t.Helper()
	offset, err := strconv.ParseInt(descriptor.Annotations[ZarfChunkOffsetAnnotation], 10, 64)
	require.NoError(t, err)
	return offset
}
