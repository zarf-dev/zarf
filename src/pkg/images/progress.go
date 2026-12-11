// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package images

import (
	"context"
	"io"
	"log/slog"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/registry"
)

// Report receives an OCI transfer's progress.
type Report func(bytesRead, totalBytes int64)

// Tracker reports OCI transfer progress.
type Tracker oci.Tracker

// StartReporting starts the progress reporter.
func (t *Tracker) StartReporting(ctx context.Context) {
	(*oci.Tracker)(t).StartReporting(ctx)
}

// StopReporting waits for the progress reporter to stop.
func (t *Tracker) StopReporting() {
	(*oci.Tracker)(t).StopReporting()
}

// TrackedTarget tracks progress while pushing to an ORAS v2 target.
type TrackedTarget struct {
	oras.Target
	*Tracker
}

// DefaultReport creates a progress logger.
//
// Deprecated: Use [oci.DefaultReport].
//
// TODO: Delete on or after v1.16.0.
func DefaultReport(l *slog.Logger, msg, name string) Report {
	return Report(oci.DefaultReport(l, msg, name))
}

// NewTrackedTarget wraps an OCI target with progress tracking.
//
// Deprecated: Use [oci.NewTrackedTarget].
//
// TODO: Delete on or after v1.16.0.
func NewTrackedTarget(target oras.Target, totalBytes int64, reporter Report) *TrackedTarget {
	tracked := oci.NewTrackedTarget(target, totalBytes, oci.Report(reporter))
	return &TrackedTarget{Target: target, Tracker: (*Tracker)(tracked.Tracker)}
}

// CopyTarget returns a tracked target for ORAS v2 copy operations.
//
// Deprecated: Use [oci.TrackedTarget.CopyTarget].
//
// TODO: Delete on or after v1.16.0.
func (tt *TrackedTarget) CopyTarget() oras.Target {
	if _, ok := tt.Target.(registry.ReferencePusher); !ok {
		return tt
	}
	tracked := oci.TrackedTarget{Target: tt.Target, Tracker: (*oci.Tracker)(tt.Tracker)}
	return tracked.CopyTarget()
}

// Push copies content to the target and records progress.
func (tt *TrackedTarget) Push(ctx context.Context, desc ocispec.Descriptor, reader io.Reader) error {
	tracked := oci.TrackedTarget{Target: tt.Target, Tracker: (*oci.Tracker)(tt.Tracker)}
	return tracked.Push(ctx, desc, reader)
}
