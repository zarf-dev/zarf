// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package spec

import (
	_ "crypto/sha256" // Register SHA-256 with go-digest.
	_ "crypto/sha512" // Register SHA-384 and SHA-512 with go-digest.
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// IsEmptyDescriptor reports whether the descriptor has an empty digest and zero size.
func IsEmptyDescriptor(descriptor ocispec.Descriptor) bool {
	return descriptor.Digest == "" && descriptor.Size == 0
}

// ValidateDescriptor checks the descriptor's digest, media type, and size.
func ValidateDescriptor(desc ocispec.Descriptor) error {
	if err := desc.Digest.Validate(); err != nil {
		return fmt.Errorf("invalid digest %q: %w", desc.Digest, err)
	}
	if desc.MediaType == "" {
		return errors.New("media type is required")
	}
	if desc.Size < 0 {
		return fmt.Errorf("invalid size %d", desc.Size)
	}
	return nil
}

// CloneDescriptor returns a deep copy of the descriptor.
func CloneDescriptor(desc ocispec.Descriptor) ocispec.Descriptor {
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

// RemoveDuplicateDescriptors skips empty descriptors and keeps the first
// descriptor for each complete digest, in input order.
func RemoveDuplicateDescriptors(descriptors []ocispec.Descriptor) []ocispec.Descriptor {
	seen := make(map[digest.Digest]bool, len(descriptors))
	result := make([]ocispec.Descriptor, 0, len(descriptors))
	for _, descriptor := range descriptors {
		if IsEmptyDescriptor(descriptor) || seen[descriptor.Digest] {
			continue
		}
		seen[descriptor.Digest] = true
		result = append(result, descriptor)
	}
	return result
}

// SumDescsSize returns the sum of the descriptors' sizes.
func SumDescsSize(descriptors []ocispec.Descriptor) int64 {
	var total int64
	for _, descriptor := range descriptors {
		total += descriptor.Size
	}
	return total
}
