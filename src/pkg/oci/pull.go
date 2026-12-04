// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"errors"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/file"
)

// PullLayersToDir writes the selected layers to dir using their OCI title paths.
// It writes archives as files so the package workflow can unpack them separately.
// A non-positive concurrency uses the transfer backend's default.
func (o *OrasRemote) PullLayersToDir(ctx context.Context, dir string, layers []ocispec.Descriptor, concurrency int) (err error) {
	dst, err := file.New(dir)
	if err != nil {
		return err
	}
	dst.SkipUnpack = true
	defer func() {
		err = errors.Join(err, dst.Close())
	}()

	ref := o.repo.Reference.String()
	report := ocitransport.DefaultReport(o.log, "pull in progress", ref)
	tracked := ocitransport.NewTrackedTarget(dst, SumDescsSize(layers), report)
	tracked.StartReporting(ctx)
	defer tracked.StopReporting()

	copyOpts := ocitransport.DefaultCopyOptions(o.log)
	copyOpts.Concurrency = concurrency
	return ocitransport.CopySelectedLayers(ctx, o.src(), ref, tracked, layers, copyOpts)
}

// CopyToTarget copies the given layers from the remote repository to the given target.
//
// Deprecated: Use [OrasRemote.PullLayersToDir] to copy package layers to disk.
func (o *OrasRemote) CopyToTarget(ctx context.Context, layers []ocispec.Descriptor, target oras.Target, copyOpts oras.CopyOptions) error {
	return ocitransport.CopySelectedLayers(ctx, o.src(), o.repo.Reference.String(), target, layers, copyOpts)
}
