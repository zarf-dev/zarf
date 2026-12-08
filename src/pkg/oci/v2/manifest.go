// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// Manifest wraps an OCI image manifest.
type Manifest struct{ v1.Manifest }

func (manifest *Manifest) validate() error {
	switch {
	case manifest == nil:
		return errors.New("expected a manifest object, got null")
	case manifest.SchemaVersion != 2:
		return fmt.Errorf("expected schema version 2, got %d", manifest.SchemaVersion)
	case manifest.Layers == nil:
		return errors.New("layers must be an array")
	}
	if err := validateDescriptor(manifest.Config); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	for i, layer := range manifest.Layers {
		if err := validateDescriptor(layer); err != nil {
			return fmt.Errorf("layer %d: %w", i, err)
		}
	}
	if manifest.Subject != nil {
		if err := validateDescriptor(*manifest.Subject); err != nil {
			return fmt.Errorf("subject: %w", err)
		}
	}
	return nil
}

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

// Locate returns the layer whose title annotation, digest, or digest encoding matches pathOrDigest.
func (manifest *Manifest) Locate(pathOrDigest string) v1.Descriptor {
	if manifest == nil {
		return v1.Descriptor{}
	}
	pathOrDigest = filepath.ToSlash(pathOrDigest)
	lookupDigest := digest.Digest(pathOrDigest)
	var titleMatch v1.Descriptor
	foundTitle := false
	for _, layer := range manifest.Layers {
		_, encoded, hasAlgorithm := strings.Cut(layer.Digest.String(), ":")
		if (layer.Digest == lookupDigest || hasAlgorithm && encoded == pathOrDigest) && layer.Digest.Validate() == nil {
			return layer
		}
		if !foundTitle && layer.Annotations[v1.AnnotationTitle] == pathOrDigest {
			titleMatch = layer
			foundTitle = true
		}
	}
	return titleMatch
}

// MarshalJSON implements json.Marshaler.
func (manifest *Manifest) MarshalJSON() ([]byte, error) { return json.Marshal(manifest.Manifest) }
