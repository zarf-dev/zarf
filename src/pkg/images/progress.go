// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package images provides image-related utilities for Zarf
package images

import (
	"fmt"
	"log/slog"

	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"oras.land/oras-go/v2"
)

// Report defines a function to log progress
type Report func(bytesRead, totalBytes int64)

// DefaultReport returns a default report function
func DefaultReport(l *slog.Logger, msg string, imageName string) Report {
	return func(bytesRead, totalBytes int64) {
		if totalBytes <= 0 {
			l.Warn("total bytes is a non-positive integer, can't report progress")
			return
		}
		percentComplete := float64(bytesRead) / float64(totalBytes) * 100
		remaining := float64(totalBytes) - float64(bytesRead)
		l.Info(msg, "name", imageName, "complete", fmt.Sprintf("%.1f%%", percentComplete), "remaining", utils.ByteFormat(remaining, 2))
	}
}

// Tracker reports progress for a transfer.
type Tracker = ocitransport.Tracker

// TrackedTarget wraps an ORAS target to track progress.
type TrackedTarget = ocitransport.TrackedTarget

// NewTrackedTarget creates a target that reports transfer progress.
func NewTrackedTarget(target oras.Target, totalBytes int64, reporter Report) *TrackedTarget {
	return ocitransport.NewTrackedTarget(target, totalBytes, reporter)
}
