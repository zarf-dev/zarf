// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	// ZarfChunkLayerMediaType identifies a chunk of a logical Zarf package file.
	ZarfChunkLayerMediaType = "application/vnd.zarf.layer.v1.chunk"
	// ZarfChunkPathAnnotation records the package-relative path reconstructed from chunks.
	ZarfChunkPathAnnotation = "dev.zarf.chunk.path"
	// ZarfChunkOffsetAnnotation records a chunk's byte offset in its logical file.
	ZarfChunkOffsetAnnotation = "dev.zarf.chunk.offset"
	// ZarfChunkTotalSizeAnnotation records the total size of a chunked logical file.
	ZarfChunkTotalSizeAnnotation = "dev.zarf.chunk.totalSize"
	// ZarfChunkedManifestAnnotation identifies the chunked Zarf OCI representation.
	ZarfChunkedManifestAnnotation = "dev.zarf.chunked"
	// ZarfChunkedManifestVersion is the supported chunked Zarf OCI representation version.
	ZarfChunkedManifestVersion = "v1"
)

// Manifest wraps an OCI image manifest.
type Manifest struct{ v1.Manifest }

// File describes one logical package file and the OCI descriptors that represent it.
type File struct {
	Path        string
	Size        int64
	Descriptors []v1.Descriptor
	Chunked     bool
}

// Locate returns the layer whose title annotation or digest matches pathOrDigest.
func (manifest *Manifest) Locate(pathOrDigest string) v1.Descriptor {
	pathOrDigest = filepath.ToSlash(pathOrDigest)
	var titleMatch v1.Descriptor
	foundTitle := false
	for _, layer := range manifest.Layers {
		if layer.Digest.Encoded() == pathOrDigest {
			return layer
		}
		//TODO: evaluate function scope - no production caller looks up a layer by descriptor digest.
		if !foundTitle && layer.Annotations[v1.AnnotationTitle] == pathOrDigest {
			titleMatch = layer
			foundTitle = true
		}
	}
	return titleMatch
}

// LocateFile resolves a package-relative path to its monolithic descriptor or ordered chunk descriptors.
// Use IndexFiles for multiple lookups in the same manifest.
func (manifest *Manifest) LocateFile(filePath string) (File, error) {
	index, err := manifest.IndexFiles()
	if err != nil {
		return File{}, err
	}
	return index.Lookup(filePath)
}

// FileIndex indexes logical package files by their package-relative paths.
type FileIndex struct {
	legacy  map[string]*v1.Descriptor // nil entries mark ambiguous titles
	chunked map[string]File
}

// IndexFiles validates the manifest's chunk topology and builds an index for file lookups.
func (manifest *Manifest) IndexFiles() (FileIndex, error) {
	chunkedFiles, err := manifest.ChunkedFiles()
	if err != nil {
		return FileIndex{}, err
	}
	index := FileIndex{
		legacy:  make(map[string]*v1.Descriptor, len(manifest.Layers)-len(chunkedFiles)),
		chunked: make(map[string]File, len(chunkedFiles)),
	}
	for i := range manifest.Layers {
		layer := &manifest.Layers[i]
		title := layer.Annotations[v1.AnnotationTitle]
		if layer.MediaType == ZarfChunkLayerMediaType || title == "" {
			continue
		}
		if _, found := index.legacy[title]; found {
			index.legacy[title] = nil
		} else {
			index.legacy[title] = layer
		}
	}
	for _, file := range chunkedFiles {
		index.chunked[file.Path] = file
	}
	return index, nil
}

// Lookup returns the logical file for filePath, or a zero File if it is absent.
func (index FileIndex) Lookup(filePath string) (File, error) {
	filePath = filepath.ToSlash(filePath)
	if file, found := index.chunked[filePath]; found {
		return file, nil
	}
	layer, found := index.legacy[filePath]
	if !found {
		return File{}, nil
	}
	if layer == nil {
		return File{}, fmt.Errorf("multiple OCI descriptors represent package file %q", filePath)
	}
	return File{Path: filePath, Size: layer.Size, Descriptors: []v1.Descriptor{*layer}}, nil
}

type chunkDescriptor struct {
	descriptor v1.Descriptor
	offset     int64
	totalSize  int64
}

// ChunkedFiles validates and returns all logical files represented by chunks.
func (manifest *Manifest) ChunkedFiles() ([]File, error) {
	representation := manifest.Annotations[ZarfChunkedManifestAnnotation]
	if representation != "" && representation != ZarfChunkedManifestVersion {
		return nil, fmt.Errorf("unsupported Zarf chunked manifest version %q", representation)
	}

	legacyPaths := make(map[string]struct{}, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		if layer.MediaType != ZarfChunkLayerMediaType {
			if title := layer.Annotations[v1.AnnotationTitle]; title != "" {
				legacyPaths[title] = struct{}{}
			}
		}
	}
	titles := make(map[string]struct{}, len(manifest.Layers))
	for title := range legacyPaths {
		titles[title] = struct{}{}
	}
	digestSizes := make(map[string]int64, len(manifest.Layers))
	groups := map[string][]chunkDescriptor{}
	for _, layer := range manifest.Layers {
		title := layer.Annotations[v1.AnnotationTitle]
		if layer.Digest != "" {
			key := layer.Digest.String()
			if size, found := digestSizes[key]; found && size != layer.Size {
				return nil, fmt.Errorf("OCI descriptors for digest %s have conflicting sizes %d and %d", layer.Digest, size, layer.Size)
			}
			digestSizes[key] = layer.Size
		}
		if layer.MediaType != ZarfChunkLayerMediaType {
			if hasChunkAnnotation(layer.Annotations) {
				return nil, fmt.Errorf("OCI descriptor %q has chunk annotations with media type %q", title, layer.MediaType)
			}
			continue
		}
		if representation == "" {
			return nil, fmt.Errorf("chunk descriptor %q is missing manifest annotation %q", title, ZarfChunkedManifestAnnotation)
		}
		if err := validatePackagePath(title); err != nil {
			return nil, fmt.Errorf("invalid chunk title %q: %w", title, err)
		}
		if _, found := titles[title]; found {
			return nil, fmt.Errorf("multiple OCI descriptors use chunk title %q", title)
		}
		titles[title] = struct{}{}

		logicalPath := layer.Annotations[ZarfChunkPathAnnotation]
		if err := validatePackagePath(logicalPath); err != nil {
			return nil, fmt.Errorf("invalid chunk path %q: %w", logicalPath, err)
		}
		if title == logicalPath {
			return nil, fmt.Errorf("chunk title %q conflicts with its logical file path", title)
		}
		if layer.Digest == "" {
			return nil, fmt.Errorf("chunk for %q has an empty digest", logicalPath)
		}
		if err := layer.Digest.Validate(); err != nil {
			return nil, fmt.Errorf("chunk for %q has an invalid digest: %w", logicalPath, err)
		}
		if layer.Size <= 0 {
			return nil, fmt.Errorf("chunk for %q has invalid size %d", logicalPath, layer.Size)
		}
		offset, err := parseChunkInteger(layer.Annotations, ZarfChunkOffsetAnnotation)
		if err != nil {
			return nil, fmt.Errorf("chunk for %q: %w", logicalPath, err)
		}
		totalSize, err := parseChunkInteger(layer.Annotations, ZarfChunkTotalSizeAnnotation)
		if err != nil {
			return nil, fmt.Errorf("chunk for %q: %w", logicalPath, err)
		}
		if totalSize <= 0 {
			return nil, fmt.Errorf("chunk for %q has invalid total size %d", logicalPath, totalSize)
		}
		if offset > totalSize || layer.Size > totalSize-offset {
			return nil, fmt.Errorf("chunk for %q at offset %d exceeds total size %d", logicalPath, offset, totalSize)
		}
		groups[logicalPath] = append(groups[logicalPath], chunkDescriptor{descriptor: layer, offset: offset, totalSize: totalSize})
	}

	for _, chunks := range groups {
		for _, chunk := range chunks {
			title := chunk.descriptor.Annotations[v1.AnnotationTitle]
			if _, found := groups[title]; found {
				return nil, fmt.Errorf("chunk title %q conflicts with a logical file path", title)
			}
		}
	}

	if representation != "" && len(groups) == 0 {
		return nil, fmt.Errorf("manifest declares chunked representation without chunk descriptors")
	}

	paths := make([]string, 0, len(groups))
	for logicalPath := range groups {
		paths = append(paths, logicalPath)
	}
	sort.Strings(paths)
	files := make([]File, 0, len(paths))
	for _, logicalPath := range paths {
		if _, found := legacyPaths[logicalPath]; found {
			return nil, fmt.Errorf("package file %q has both chunked and unchunked descriptors", logicalPath)
		}
		chunks := groups[logicalPath]
		sort.Slice(chunks, func(i, j int) bool {
			if chunks[i].offset != chunks[j].offset {
				return chunks[i].offset < chunks[j].offset
			}
			return chunks[i].descriptor.Annotations[v1.AnnotationTitle] < chunks[j].descriptor.Annotations[v1.AnnotationTitle]
		})
		totalSize := chunks[0].totalSize
		expectedOffset := int64(0)
		descriptors := make([]v1.Descriptor, 0, len(chunks))
		for _, chunk := range chunks {
			if chunk.totalSize != totalSize {
				return nil, fmt.Errorf("chunks for %q have conflicting total sizes", logicalPath)
			}
			if chunk.offset < expectedOffset {
				return nil, fmt.Errorf("chunks for %q overlap at offset %d", logicalPath, chunk.offset)
			}
			if chunk.offset > expectedOffset {
				return nil, fmt.Errorf("chunks for %q have a gap before offset %d", logicalPath, chunk.offset)
			}
			expectedOffset += chunk.descriptor.Size
			descriptors = append(descriptors, chunk.descriptor)
		}
		if expectedOffset != totalSize {
			return nil, fmt.Errorf("chunks for %q end at %d instead of total size %d", logicalPath, expectedOffset, totalSize)
		}
		files = append(files, File{Path: logicalPath, Size: totalSize, Descriptors: descriptors, Chunked: true})
	}
	return files, nil
}

func hasChunkAnnotation(annotations map[string]string) bool {
	_, hasPath := annotations[ZarfChunkPathAnnotation]
	_, hasOffset := annotations[ZarfChunkOffsetAnnotation]
	_, hasTotalSize := annotations[ZarfChunkTotalSizeAnnotation]
	return hasPath || hasOffset || hasTotalSize
}

func parseChunkInteger(annotations map[string]string, key string) (int64, error) {
	value, found := annotations[key]
	if !found || value == "" {
		return 0, fmt.Errorf("missing annotation %q", key)
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("invalid annotation %q value %q", key, value)
	}
	return parsed, nil
}

func validatePackagePath(path string) error {
	if path == "" || path == "." || strings.Contains(path, `\`) || !fs.ValidPath(path) {
		return fmt.Errorf("must be a canonical relative slash path")
	}
	return nil
}

// MarshalJSON implements json.Marshaler.
func (manifest *Manifest) MarshalJSON() ([]byte, error) { return json.Marshal(manifest.Manifest) }
