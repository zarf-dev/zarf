// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package logger

import (
	"log/slog"
	"time"
)

const (
	eventKey           = "event"
	operationKey       = "operation"
	scopeKey           = "scope"
	durationKey        = "duration"
	failedOperationKey = "failedOperation"
	failedScopeKey     = "failedScope"
)

// LifecycleEvent is a state or milestone of an operation.
type LifecycleEvent string

// Events emitted by operation owners.
const (
	Started   LifecycleEvent = "started"
	Completed LifecycleEvent = "completed"
	Skipped   LifecycleEvent = "skipped"
	Progress  LifecycleEvent = "progress"
)

// Event adds a lifecycle event to a log entry.
func Event(event LifecycleEvent) slog.Attr {
	return slog.String(eventKey, string(event))
}

// Duration adds elapsed time to a log entry at millisecond precision.
func Duration(elapsed time.Duration) slog.Attr {
	return slog.Duration(durationKey, elapsed.Truncate(time.Millisecond))
}
