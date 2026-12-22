// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"fmt"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/utils"
)

// PushPackage publishes the Zarf package and returns the OCI index descriptor
// written to the destination tag.
func (r *Remote) PushPackage(ctx context.Context, pkgLayout *layout.PackageLayout, opts PublishOptions) (ocispec.Descriptor, error) {
	l := logger.From(ctx)

	start := time.Now()
	if opts.OCIConcurrency == 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}

	if !pkgLayout.IsPushable() {
		return ocispec.Descriptor{}, fmt.Errorf("package layout is not pushable; manifest cache must be computed before publishing")
	}

	copyOpts := r.Remote.GetDefaultCopyOpts()
	copyOpts.Concurrency = opts.OCIConcurrency
	// log the manifest descriptor size to monitor for any reported errors >4mb
	manifestDesc, err := pkgLayout.Resolve(ctx, pkgLayout.Digest().String())
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolving package manifest: %w", err)
	}

	totalSize := pkgLayout.TotalSize()
	l.Info("pushing package to registry", "destination", r.Reference().String(),
		"architecture", pkgLayout.Definition().Build.Architecture,
		"size", utils.ByteFormat(float64(totalSize), 2),
		"manifestSize", utils.ByteFormat(float64(manifestDesc.Size), 2))

	report := oci.DefaultReport(l, "package publish in progress", r.Reference().String())
	var indexDesc ocispec.Descriptor
	err = Retry(ctx, opts.Retries, func() error {
		// Copy the manifest and its dependencies by digest.
		if err := oci.WithCopyProgress(ctx, r.Repo(), totalSize, report, func(target oras.Target) error {
			return oras.CopyGraph(ctx, pkgLayout, target, manifestDesc, copyOpts.CopyGraphOptions)
		}); err != nil {
			return err
		}

		var err error
		indexDesc, err = r.publishPackageIndex(ctx, r.Reference().GetReference(), manifestDesc)
		return err
	})
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("publish failed: %w", err)
	}

	l.Info("completed package publish", "destination", r.Reference().String(),
		"duration", time.Since(start).Round(100*time.Millisecond))

	return indexDesc, nil
}

func (r *Remote) publishPackageIndex(ctx context.Context, tag string, manifest ocispec.Descriptor) (ocispec.Descriptor, error) {
	// Keep package index digests stable across local publishing and registry copies.
	index, err := r.StageIndex(ctx, tag, ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageManifest,
		Digest:    manifest.Digest,
		Size:      manifest.Size,
	})
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	if err := r.Tag(ctx, index, tag); err != nil {
		return ocispec.Descriptor{}, err
	}
	// Avoid embedding the index contents in artifacts that use it as a subject.
	index.Data = nil
	return index, nil
}
