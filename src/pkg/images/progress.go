// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package images

import (
	"log/slog"

	"github.com/oras-project/oras-go/v3"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
)

// Report is the OCI transfer progress callback. See [ociv2.Report].
type Report = ociv2.Report

// Tracker reports OCI transfer progress. See [ociv2.Tracker].
type Tracker = ociv2.Tracker

// TrackedTarget tracks progress while pushing to an OCI target. See [ociv2.TrackedTarget].
type TrackedTarget = ociv2.TrackedTarget

// DefaultReport creates a progress logger.
//
// Deprecated: As of Zarf v1.2.0, use [ociv2.DefaultReport].
// This function is eligible for removal starting in Zarf v1.6.0.
func DefaultReport(l *slog.Logger, msg, name string) Report {
	return ociv2.DefaultReport(l, msg, name)
}

// NewTrackedTarget wraps an OCI target with progress tracking.
//
// Deprecated: As of Zarf v1.2.0, use [ociv2.NewTrackedTarget].
// This function is eligible for removal starting in Zarf v1.6.0.
func NewTrackedTarget(target oras.Target, totalBytes int64, reporter Report) *TrackedTarget {
	return ociv2.NewTrackedTarget(target, totalBytes, reporter)
}
