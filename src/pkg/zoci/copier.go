// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"fmt"

	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// CopyPackage copies a Zarf package from one OCI repository to another.
//
// Deprecated: Open both endpoints with [NewPackageRemote] and call
// [PackageRemote.CopyFrom] on the destination.
func CopyPackage(ctx context.Context, src *Remote, dst *Remote, opts PublishOptions) error {
	return packageRemoteFromLegacy(dst).CopyFrom(ctx, packageRemoteFromLegacy(src), opts)
}

// CopyFrom copies the source package for its configured platform into this
// repository. It keeps the source selector unless opts.Tag overrides it.
func (r *PackageRemote) CopyFrom(ctx context.Context, src *PackageRemote, opts PublishOptions) error {
	if opts.OCIConcurrency <= 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	// Resolve the root digest of the source package (manifest or index)
	srcRoot, err := src.ResolveRoot(ctx)
	if err != nil {
		return err
	}
	tag := src.ref.GetReference()
	if opts.Tag != "" {
		tag = opts.Tag
	}

	l := logger.From(ctx)
	err = Retry(ctx, opts.Retries, func() error {
		l.Info("copying package", "src", src.ref.String(), "dst", r.ref.String(), "ref", srcRoot.Digest.String())

		publishedDesc, err := r.repository.CopyByDigest(ctx, src.repository, srcRoot.Digest, opts.OCIConcurrency, r.log)
		if err != nil {
			return err
		}
		return r.updateIndex(ctx, tag, publishedDesc)
	})
	if err != nil {
		return fmt.Errorf("copy failed after retries: %w", err)
	}

	l.Info("package copied successfully",
		"source", src.ref.String(),
		"destination", r.ref.String(),
		"tag", tag,
	)
	return nil
}
