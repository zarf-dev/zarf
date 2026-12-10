// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package spec provides operations on OCI image manifests and descriptors.
package spec

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// ValidateManifest checks the manifest version, layer array, and descriptors.
func ValidateManifest(manifest *ocispec.Manifest) error {
	switch {
	case manifest == nil:
		return errors.New("expected a manifest object, got null")
	case manifest.SchemaVersion != 2:
		return fmt.Errorf("expected schema version 2, got %d", manifest.SchemaVersion)
	case manifest.Layers == nil:
		return errors.New("layers must be an array")
	}
	if err := ValidateDescriptor(manifest.Config); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	for i, layer := range manifest.Layers {
		if err := ValidateDescriptor(layer); err != nil {
			return fmt.Errorf("layer %d: %w", i, err)
		}
	}
	if manifest.Subject != nil {
		if err := ValidateDescriptor(*manifest.Subject); err != nil {
			return fmt.Errorf("subject: %w", err)
		}
	}
	return nil
}

// CloneManifest returns a deep copy of the manifest.
func CloneManifest(manifest *ocispec.Manifest) *ocispec.Manifest {
	result := *manifest
	result.Config = CloneDescriptor(manifest.Config)
	result.Layers = slices.Clone(manifest.Layers)
	for i := range result.Layers {
		result.Layers[i] = CloneDescriptor(result.Layers[i])
	}
	if manifest.Subject != nil {
		subject := CloneDescriptor(*manifest.Subject)
		result.Subject = &subject
	}
	result.Annotations = maps.Clone(manifest.Annotations)
	return &result
}

// LocateLayer finds a layer by digest, digest encoding, or title annotation.
// A valid digest match takes precedence over the first title match.
// It returns a zero descriptor if no layer matches.
func LocateLayer(manifest *ocispec.Manifest, pathOrDigest string) ocispec.Descriptor {
	if manifest == nil {
		return ocispec.Descriptor{}
	}
	pathOrDigest = filepath.ToSlash(pathOrDigest)
	lookupDigest := digest.Digest(pathOrDigest)
	var titleMatch ocispec.Descriptor
	foundTitle := false
	for _, layer := range manifest.Layers {
		_, encoded, hasAlgorithm := strings.Cut(layer.Digest.String(), ":")
		if (layer.Digest == lookupDigest || hasAlgorithm && encoded == pathOrDigest) && layer.Digest.Validate() == nil {
			return layer
		}
		if !foundTitle && layer.Annotations[ocispec.AnnotationTitle] == pathOrDigest {
			titleMatch = layer
			foundTitle = true
		}
	}
	return titleMatch
}
