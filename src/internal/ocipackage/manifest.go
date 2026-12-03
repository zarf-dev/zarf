// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocipackage

import (
	"path/filepath"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// LocateLayer finds a package layer by title or encoded digest. Digest matches take precedence.
func LocateLayer(manifest *ocispec.Manifest, pathOrDigest string) ocispec.Descriptor {
	pathOrDigest = filepath.ToSlash(pathOrDigest)
	var titleMatch ocispec.Descriptor
	foundTitle := false
	for _, layer := range manifest.Layers {
		if layer.Digest.Encoded() == pathOrDigest {
			return layer
		}
		if !foundTitle && layer.Annotations[ocispec.AnnotationTitle] == pathOrDigest {
			titleMatch = layer
			foundTitle = true
		}
	}
	return titleMatch
}
