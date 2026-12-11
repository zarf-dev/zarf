// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"fmt"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// GetDefaultCopyOpts returns the default copy options.
func (o *Remote) GetDefaultCopyOpts() oras.CopyOptions {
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
