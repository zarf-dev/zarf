// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// Manifest wraps an OCI image manifest.
type Manifest struct{ v1.Manifest }

func (manifest *Manifest) clone() *Manifest {
	result := *manifest
	result.Config = cloneDescriptor(manifest.Config)
	result.Layers = slices.Clone(manifest.Layers)
	for i := range result.Layers {
		result.Layers[i] = cloneDescriptor(result.Layers[i])
	}
	if manifest.Subject != nil {
		subject := cloneDescriptor(*manifest.Subject)
		result.Subject = &subject
	}
	result.Annotations = maps.Clone(manifest.Annotations)
	return &result
}

func cloneDescriptor(desc v1.Descriptor) v1.Descriptor {
	desc.Annotations = maps.Clone(desc.Annotations)
	desc.Data = slices.Clone(desc.Data)
	desc.URLs = slices.Clone(desc.URLs)
	if desc.Platform != nil {
		platform := *desc.Platform
		platform.OSFeatures = slices.Clone(platform.OSFeatures)
		desc.Platform = &platform
	}
	return desc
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

// MarshalJSON implements json.Marshaler.
func (manifest *Manifest) MarshalJSON() ([]byte, error) { return json.Marshal(manifest.Manifest) }
