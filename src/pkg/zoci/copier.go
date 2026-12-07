// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"cmp"
	"context"
	"fmt"

	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// CopyPackageV2 copies a Zarf package from one OCI registry to another using ORAS with retry.
// It publishes under opts.Tag, the destination selector, the source tag, or at the digest
// without a tag, in that order.
func CopyPackageV2(ctx context.Context, src *RemoteV2, dst *RemoteV2, opts PublishOptions) (err error) {
	if opts.OCIConcurrency <= 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	sourceRef := src.Reference()
	destinationRef := dst.Reference()
	destinationSelector := cmp.Or(opts.Tag, destinationRef.GetReference(), sourceRef.Tag, sourceRef.Digest)
	if _, err := dst.Repo().ParseReference(destinationSelector); err != nil {
		return fmt.Errorf("invalid destination selector: %w", err)
	}

	// Resolve the root digest of the source package (manifest or index)
	srcRoot, err := src.ResolveRoot(ctx)
	if err != nil {
		return err
	}
	srcRef := srcRoot.Digest.String()

	copyOpts := dst.OrasRemote.GetDefaultCopyOpts()
	copyOpts.Concurrency = opts.OCIConcurrency

	err = Retry(ctx, opts.Retries,
		func() error {
			logger.From(ctx).Info("copying package",
				"src", sourceRef.String(),
				"dst", destinationRef.String(),
				"ref", srcRef,
			)

			source := src.Repo()      // implements oras.ReadOnlyTarget
			destination := dst.Repo() // implements oras.Target

			// 1) Copy by digest from source → destination
			publishedDesc, copyErr := oras.Copy(ctx, source, srcRef, destination, "", copyOpts)
			if copyErr != nil {
				return copyErr
			}

			return dst.publishPackageIndex(ctx, destinationSelector, publishedDesc)
		},
	)
	if err != nil {
		return fmt.Errorf("copy failed after retries: %w", err)
	}

	logger.From(ctx).Info("package copied successfully",
		"source", sourceRef.String(),
		"destination", destinationRef.String(),
		"tag", destinationSelector,
	)
	return nil
}
