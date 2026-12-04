// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"fmt"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/utils"
)

// PushPackage publishes the zarf package to the remote repository.
func (r *RemoteV2) PushPackage(ctx context.Context, pkgLayout *layout.PackageLayout, opts PublishOptions) (_ ocispec.Descriptor, err error) {
	l := logger.From(ctx)

	start := time.Now()
	if opts.OCIConcurrency == 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	if !pkgLayout.IsPushable() {
		return ocispec.Descriptor{}, fmt.Errorf("package layout is not pushable; manifest cache must be computed before publishing")
	}

	copyOpts := r.OrasRemote.GetDefaultCopyOpts()
	copyOpts.Concurrency = opts.OCIConcurrency
	// log the manifest descriptor size to monitor for any reported errors >4mb
	manifestDesc, err := pkgLayout.Resolve(ctx, pkgLayout.Digest())
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolving package manifest: %w", err)
	}

	totalSize := pkgLayout.TotalSize()
	l.Info("pushing package to registry", "destination", r.Reference().String(),
		"architecture", pkgLayout.Definition().Build.Architecture,
		"size", utils.ByteFormat(float64(totalSize), 2),
		"manifestSize", utils.ByteFormat(float64(manifestDesc.Size), 2))

	err = Retry(ctx, opts.Retries, func() error {
		trackedRemote := ociv2.NewTrackedTarget(
			r.Repo(),
			totalSize,
			ociv2.DefaultReport(r.Log(), "package publish in progress", r.Reference().String()),
		)
		trackedRemote.StartReporting(ctx)
		defer trackedRemote.StopReporting()

		// Copy the manifest and its dependencies by digest.
		if err := oras.CopyGraph(ctx, pkgLayout, trackedRemote, manifestDesc, copyOpts.CopyGraphOptions); err != nil {
			return err
		}

		return r.publishPackageIndex(ctx, r.Reference().GetReference(), manifestDesc)
	},
	)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("publish failed: %w", err)
	}

	l.Info("completed package publish", "destination", r.Reference().String(),
		"duration", time.Since(start).Round(100*time.Millisecond))

	return manifestDesc, nil
}

func (r *RemoteV2) publishPackageIndex(ctx context.Context, tag string, manifest ocispec.Descriptor) error {
	// Keep package index digests stable across local publishing and registry copies.
	index, err := r.StageIndex(ctx, tag, ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageManifest,
		Digest:    manifest.Digest,
		Size:      manifest.Size,
	})
	if err != nil {
		return err
	}
	return r.Tag(ctx, index, tag)
}
