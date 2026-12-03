// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"fmt"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/utils"
)

// PushPackage publishes a Zarf package to the remote repository.
//
// Deprecated: Use [NewPackageRemote] and [PackageRemote.PushPackage].
func (r *Remote) PushPackage(ctx context.Context, pkgLayout *layout.PackageLayout, opts PublishOptions) (ocispec.Descriptor, error) {
	return packageRemoteFromLegacy(r).pushPackage(ctx, pkgLayout, opts, r.UpdateIndex)
}

// PushPackage publishes a Zarf package to the remote's selected tag.
func (r *PackageRemote) PushPackage(ctx context.Context, pkgLayout *layout.PackageLayout, opts PublishOptions) (ocispec.Descriptor, error) {
	return r.pushPackage(ctx, pkgLayout, opts, func(ctx context.Context, tag string, desc ocispec.Descriptor) error {
		return ocipackage.UpdateIndex(ctx, r.repository, tag, &r.platform, desc)
	})
}

func (r *PackageRemote) pushPackage(ctx context.Context, pkgLayout *layout.PackageLayout, opts PublishOptions, updateIndex func(context.Context, string, ocispec.Descriptor) error) (ocispec.Descriptor, error) {
	l := logger.From(ctx)

	start := time.Now()
	if opts.OCIConcurrency == 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	if !pkgLayout.IsPushable() {
		return ocispec.Descriptor{}, fmt.Errorf("package layout is not pushable; manifest cache must be computed before publishing")
	}

	// log the manifest descriptor size to monitor for any reported errors >4mb
	manifestDesc, err := pkgLayout.Resolve(ctx, pkgLayout.Digest())
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolving package manifest: %w", err)
	}

	totalSize := pkgLayout.TotalSize()
	destination := r.ref.String()
	l.Info("pushing package to registry", "destination", destination,
		"architecture", pkgLayout.Definition().Build.Architecture,
		"size", utils.ByteFormat(float64(totalSize), 2),
		"manifestSize", utils.ByteFormat(float64(manifestDesc.Size), 2))

	report := ocitransport.DefaultReport(r.log, "package publish in progress", destination)
	err = Retry(ctx, opts.Retries, func() error {
		// Upload the graph first so the tagged index never points at missing content.
		if err := r.repository.PushGraph(ctx, pkgLayout, manifestDesc, opts.OCIConcurrency, r.log, totalSize, report); err != nil {
			return err
		}

		return updateIndex(ctx, r.ref.Selector(), manifestDesc)
	})
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("publish failed: %w", err)
	}

	l.Info("completed package publish", "destination", destination,
		"duration", time.Since(start).Round(100*time.Millisecond))

	return manifestDesc, nil
}
