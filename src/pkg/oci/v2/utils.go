// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// IsEmptyDescriptor returns true if the given descriptor is empty.
func IsEmptyDescriptor(descriptor ocispec.Descriptor) bool {
	return descriptor.Digest == "" && descriptor.Size == 0
}

func validateDescriptor(desc ocispec.Descriptor) error {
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

// RemoveDuplicateDescriptors removes duplicates by their complete digest.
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

// SumDescsSize returns the size of all the descriptors added together
func SumDescsSize(descriptors []ocispec.Descriptor) int64 {
	var total int64
	for _, descriptor := range descriptors {
		total += descriptor.Size
	}
	return total
}

// GetDefaultCopyOpts returns the default copy options
func (o *OrasRemote) GetDefaultCopyOpts() oras.CopyOptions {
	options := oras.DefaultCopyOptions
	options.Concurrency = DefaultConcurrency
	options.OnCopySkipped = func(ctx context.Context, descriptor ocispec.Descriptor) error {
		logLayer(ctx, descriptor, "skipped")
		return nil
	}
	options.PostCopy = func(ctx context.Context, descriptor ocispec.Descriptor) error {
		logLayer(ctx, descriptor, "copied")
		return nil
	}
	return options
}

// logLayer prints a debug message when a layer has been successfully published/pulled to/from a registry.
func logLayer(ctx context.Context, descriptor ocispec.Descriptor, operation string) {
	title := descriptor.Annotations[ocispec.AnnotationTitle]
	if title == "" {
		title = fmt.Sprintf("[%s]", descriptor.MediaType)
	}
	shortDigest := descriptor.Digest.String()
	if _, encoded, ok := strings.Cut(shortDigest, ":"); ok {
		shortDigest = encoded
	}
	if len(shortDigest) > 12 {
		shortDigest = shortDigest[:12]
	}
	logger.From(ctx).DebugContext(ctx, "operation successful", "layer", fmt.Sprintf("%s %s", shortDigest, title), "operation", operation)
}
