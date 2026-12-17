// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"cmp"
	"context"
	"fmt"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// CopyPackage copies a Zarf package from one OCI registry to another using ORAS with retry.
// It publishes under opts.Tag, the destination selector, the source tag, or at the digest
// without a tag, in that order.
// A digest destination preserves the full source graph and must match its root digest.
// A tag destination publishes the requested platform in the destination index.
// Copies preserve the source layers, so opts.MaxLayerSizeMB must be zero.
func CopyPackage(ctx context.Context, src *Remote, dst *Remote, opts PublishOptions) (err error) {
	if opts.MaxLayerSizeMB != 0 {
		return fmt.Errorf("max layer size is not supported when copying between registries")
	}
	if opts.OCIConcurrency <= 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	sourceRef := src.Reference()
	destinationRef := dst.Reference()
	source := src.Repo()
	destination := dst.Repo()
	destinationSelector := cmp.Or(opts.Tag, destinationRef.GetReference(), sourceRef.Tag(), sourceRef.Digest())
	selector, err := destination.ParseReference(destinationSelector)
	if err != nil {
		return fmt.Errorf("invalid destination selector: %w", err)
	}
	copyByDigest := selector.Digest != ""

	var srcRoot ocispec.Descriptor
	selectorKind := "tag"
	if copyByDigest {
		selectorKind = "digest"
		srcRoot, err = source.Resolve(ctx, sourceRef.GetReference())
	} else {
		srcRoot, err = src.ResolveRoot(ctx)
	}
	if err != nil {
		return err
	}
	srcRef := srcRoot.Digest.String()
	if copyByDigest && selector.Digest != srcRef {
		return fmt.Errorf("destination digest %s does not match source digest %s", selector.Digest, srcRef)
	}

	copyOpts := dst.Remote.GetDefaultCopyOpts()
	copyOpts.Concurrency = opts.OCIConcurrency

	err = Retry(ctx, opts.Retries,
		func() error {
			logger.From(ctx).Info("copying package",
				"src", sourceRef.String(),
				"dst", destinationRef.String(),
				"ref", srcRef,
			)

			if copyByDigest {
				return oras.CopyGraph(ctx, source, destination, srcRoot, copyOpts.CopyGraphOptions)
			}

			publishedDesc, copyErr := oras.Copy(ctx, source, srcRef, destination, "", copyOpts)
			if copyErr != nil {
				return copyErr
			}

			_, err := dst.publishPackageIndex(ctx, destinationSelector, publishedDesc)
			return err
		},
	)
	if err != nil {
		return fmt.Errorf("copy failed after retries: %w", err)
	}

	logger.From(ctx).Info("package copied successfully",
		"source", sourceRef.String(),
		"destination", destinationRef.String(),
		selectorKind, destinationSelector,
	)
	return nil
}
