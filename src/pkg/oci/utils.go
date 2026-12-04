// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"oras.land/oras-go/v2"
)

// IsEmptyDescriptor returns true if the given descriptor is empty.
func IsEmptyDescriptor(descriptor ocispec.Descriptor) bool {
	return descriptor.Digest == "" && descriptor.Size == 0
}

// RemoveDuplicateDescriptors removes duplicate descriptors from the given list.
func RemoveDuplicateDescriptors(descriptors []ocispec.Descriptor) []ocispec.Descriptor {
	seen := make(map[string]bool, len(descriptors))
	result := make([]ocispec.Descriptor, 0, len(descriptors))
	for _, descriptor := range descriptors {
		if IsEmptyDescriptor(descriptor) || seen[descriptor.Digest.Encoded()] {
			continue
		}
		seen[descriptor.Digest.Encoded()] = true
		result = append(result, descriptor)
	}
	return result
}

// SumDescsSize returns the size of all the descriptors added together
func SumDescsSize(descriptors []ocispec.Descriptor) int64 {
	var total int64
	for _, descriptor := range descriptors {
		total += descriptor.Size
	}
	return total
}

// GetDefaultCopyOpts returns the default ORAS copy options.
//
// Deprecated: [OrasRemote.PullLayersToDir] configures copy defaults internally.
func (o *OrasRemote) GetDefaultCopyOpts() oras.CopyOptions {
	return ocitransport.DefaultCopyOptions(o.log)
}
