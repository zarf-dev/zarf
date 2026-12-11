// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package layout

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
)

// A package file larger than the publisher's maximum layer size is stored as consecutive chunk layers.
// Each chunk layer is titled "<path>.chunk-<offset>" and annotated with the file it belongs to,
// so consumers can reassemble and verify the original file.
const (
	// ZarfChunkLayerMediaType is the media type of a layer holding one chunk of a package file.
	ZarfChunkLayerMediaType = "application/vnd.zarf.layer.v1.chunk"
	// ChunkPathAnnotation is the package-relative path of the file a chunk belongs to.
	ChunkPathAnnotation = "dev.zarf.chunk.path"
	// ChunkOffsetAnnotation is the byte offset of a chunk in its file.
	ChunkOffsetAnnotation = "dev.zarf.chunk.offset"
	// ChunkFileSizeAnnotation is the size of the file a chunk belongs to.
	ChunkFileSizeAnnotation = "dev.zarf.chunk.totalSize"
	// ChunkFileDigestAnnotation is the digest of the file a chunk belongs to.
	ChunkFileDigestAnnotation = "dev.zarf.chunk.digest"
)

// PackageFile is a package file and the OCI layers that store it.
type PackageFile struct {
	// Path is the package-relative slash path of the file.
	Path string
	// Digest is the digest of the whole file.
	Digest godigest.Digest
	// Size is the size of the whole file.
	Size int64
	// Layers holds the file's single layer, or its chunk layers in file order.
	Layers []ocispec.Descriptor
}

// Chunked reports whether the file is stored as chunk layers.
func (f PackageFile) Chunked() bool {
	return len(f.Layers) > 0 && f.Layers[0].MediaType == ZarfChunkLayerMediaType
}

// PackageFiles finds package files in an OCI manifest, including files stored as chunks.
type PackageFiles struct {
	manifest *ocispec.Manifest
	chunked  map[string]PackageFile
}

// IndexPackageFiles validates the chunk layers in manifest and indexes the files they store.
func IndexPackageFiles(manifest *ocispec.Manifest) (PackageFiles, error) {
	files := PackageFiles{manifest: manifest, chunked: map[string]PackageFile{}}
	if manifest == nil {
		return files, nil
	}
	chunked, err := ChunkedFiles(manifest.Layers)
	if err != nil {
		return PackageFiles{}, err
	}
	for _, file := range chunked {
		files.chunked[file.Path] = file
	}
	return files, nil
}

// Find returns the package file at path and whether the manifest stores it.
func (f PackageFiles) Find(path string) (PackageFile, bool) {
	if file, found := f.chunked[path]; found {
		return file, true
	}
	layer := spec.LocateLayer(f.manifest, path)
	if spec.IsEmptyDescriptor(layer) {
		return PackageFile{}, false
	}
	return PackageFile{Path: path, Digest: layer.Digest, Size: layer.Size, Layers: []ocispec.Descriptor{layer}}, true
}

// ChunkedFiles validates the chunk layers in layers and returns the files they store, ordered by path.
// Every chunk of each file must be present.
func ChunkedFiles(layers []ocispec.Descriptor) ([]PackageFile, error) {
	titles := map[string]struct{}{}
	for _, layer := range layers {
		if layer.MediaType == ZarfChunkLayerMediaType {
			continue
		}
		if hasChunkAnnotation(layer.Annotations) {
			return nil, fmt.Errorf("layer %q has chunk annotations but media type %q", layer.Annotations[ocispec.AnnotationTitle], layer.MediaType)
		}
		if title := layer.Annotations[ocispec.AnnotationTitle]; title != "" {
			titles[title] = struct{}{}
		}
	}

	type chunk struct {
		layer  ocispec.Descriptor
		offset int64
	}
	files := map[string]*PackageFile{}
	chunks := map[string][]chunk{}
	for _, layer := range layers {
		if layer.MediaType != ZarfChunkLayerMediaType {
			continue
		}
		title := layer.Annotations[ocispec.AnnotationTitle]
		path := layer.Annotations[ChunkPathAnnotation]
		if err := validatePackagePath(path); err != nil {
			return nil, fmt.Errorf("chunk %q has invalid file path %q: %w", title, path, err)
		}
		offset, err := chunkInteger(layer.Annotations, ChunkOffsetAnnotation)
		if err != nil {
			return nil, fmt.Errorf("chunk of %q: %w", path, err)
		}
		if title != chunkTitle(path, offset) {
			return nil, fmt.Errorf("chunk of %q at offset %d has title %q, expected %q", path, offset, title, chunkTitle(path, offset))
		}
		if _, found := titles[title]; found {
			return nil, fmt.Errorf("multiple layers are titled %q", title)
		}
		titles[title] = struct{}{}
		if err := layer.Digest.Validate(); err != nil {
			return nil, fmt.Errorf("chunk %q has an invalid digest: %w", title, err)
		}
		if layer.Size <= 0 {
			return nil, fmt.Errorf("chunk %q has invalid size %d", title, layer.Size)
		}
		size, err := chunkInteger(layer.Annotations, ChunkFileSizeAnnotation)
		if err != nil {
			return nil, fmt.Errorf("chunk %q: %w", title, err)
		}
		fileDigest, err := godigest.Parse(layer.Annotations[ChunkFileDigestAnnotation])
		if err != nil {
			return nil, fmt.Errorf("chunk %q has an invalid file digest: %w", title, err)
		}
		file, found := files[path]
		if !found {
			file = &PackageFile{Path: path, Digest: fileDigest, Size: size}
			files[path] = file
		} else if file.Size != size || file.Digest != fileDigest {
			return nil, fmt.Errorf("chunks of %q disagree on the file's size or digest", path)
		}
		chunks[path] = append(chunks[path], chunk{layer: layer, offset: offset})
	}

	result := make([]PackageFile, 0, len(files))
	for path, file := range files {
		if _, found := titles[path]; found {
			return nil, fmt.Errorf("package file %q is stored as both a layer and chunks", path)
		}
		fileChunks := chunks[path]
		slices.SortFunc(fileChunks, func(a, b chunk) int { return cmp.Compare(a.offset, b.offset) })
		var next int64
		for _, c := range fileChunks {
			if c.offset != next {
				return nil, fmt.Errorf("chunks of %q are not contiguous at offset %d", path, next)
			}
			next += c.layer.Size
			file.Layers = append(file.Layers, c.layer)
		}
		if next != file.Size {
			return nil, fmt.Errorf("chunks of %q cover %d bytes, expected %d", path, next, file.Size)
		}
		result = append(result, *file)
	}
	slices.SortFunc(result, func(a, b PackageFile) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}

// AssembleChunks writes file's chunks to dst in order, reading each chunk layer from open,
// and verifies the size and digest of the result.
func AssembleChunks(dst io.Writer, file PackageFile, open func(ocispec.Descriptor) (io.ReadCloser, error)) error {
	if err := file.Digest.Validate(); err != nil {
		return fmt.Errorf("invalid digest for %q: %w", file.Path, err)
	}
	digester := file.Digest.Algorithm().Digester()
	dst = io.MultiWriter(dst, digester.Hash())
	var written int64
	for _, layer := range file.Layers {
		n, err := copyChunk(dst, layer, open)
		written += n
		if err != nil {
			return fmt.Errorf("assembling %q from chunk %q: %w", file.Path, layer.Annotations[ocispec.AnnotationTitle], err)
		}
	}
	if written != file.Size {
		return fmt.Errorf("assembled %q has size %d, expected %d", file.Path, written, file.Size)
	}
	if actual := digester.Digest(); actual != file.Digest {
		return fmt.Errorf("assembled %q has digest %s, expected %s", file.Path, actual, file.Digest)
	}
	return nil
}

func copyChunk(dst io.Writer, layer ocispec.Descriptor, open func(ocispec.Descriptor) (io.ReadCloser, error)) (_ int64, err error) {
	reader, err := open(layer)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, reader.Close()) }()
	// Read one extra byte to detect chunks longer than their descriptor.
	n, err := io.Copy(dst, io.LimitReader(reader, layer.Size+1))
	if err != nil {
		return n, err
	}
	if n != layer.Size {
		return n, fmt.Errorf("chunk has size %d, expected %d", n, layer.Size)
	}
	return n, nil
}

// chunkTitle returns the title of the chunk of path at offset.
func chunkTitle(path string, offset int64) string {
	return path + ".chunk-" + strconv.FormatInt(offset, 10)
}

// isChunkableFile reports whether a package file may be stored as chunks: a component archive.
func isChunkableFile(path string) bool {
	name, found := strings.CutPrefix(path, ComponentsDir+"/")
	return found && strings.HasSuffix(name, ".tar") && !strings.Contains(name, "/")
}

func hasChunkAnnotation(annotations map[string]string) bool {
	for _, key := range []string{ChunkPathAnnotation, ChunkOffsetAnnotation, ChunkFileSizeAnnotation, ChunkFileDigestAnnotation} {
		if _, found := annotations[key]; found {
			return true
		}
	}
	return false
}

func chunkInteger(annotations map[string]string, key string) (int64, error) {
	value, err := strconv.ParseInt(annotations[key], 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("invalid annotation %q value %q", key, annotations[key])
	}
	return value, nil
}

func validatePackagePath(path string) error {
	if path == "." || strings.Contains(path, `\`) || !fs.ValidPath(path) {
		return errors.New("must be a relative slash path")
	}
	return nil
}
