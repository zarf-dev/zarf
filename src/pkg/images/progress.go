// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package images provides image-related utilities for Zarf
package images

import (
	"log/slog"

	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"oras.land/oras-go/v2"
)

// Report defines a function to log transfer progress.
//
// Deprecated: Zarf's transfer operations manage progress reporting internally.
type Report func(bytesRead, totalBytes int64)

// DefaultReport returns a callback that logs transfer progress.
//
// Deprecated: Zarf's transfer operations manage progress reporting internally.
func DefaultReport(l *slog.Logger, msg string, imageName string) Report {
	return ocitransport.DefaultReport(l, msg, imageName)
}

// Tracker reports progress for a transfer.
//
// Deprecated: Zarf's transfer operations manage progress tracking internally.
type Tracker = ocitransport.Tracker

// TrackedTarget wraps an ORAS target to track progress.
//
// Deprecated: Zarf's transfer operations manage progress tracking internally.
// FIXME: probably can delete these types
type TrackedTarget = ocitransport.TrackedTarget

// NewTrackedTarget creates a target that reports transfer progress.
//
// Deprecated: Zarf's transfer operations manage progress tracking internally.
func NewTrackedTarget(target oras.Target, totalBytes int64, reporter Report) *TrackedTarget {
	return ocitransport.NewTrackedTarget(target, totalBytes, reporter)
}
