// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package logger

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"time"
)

// outputHandler applies Zarf's log formatting at every level while retaining
// slog.Logger for callers and integrations.
type outputHandler struct {
	slog.Handler
	human bool
}

func (h *outputHandler) Handle(ctx context.Context, record slog.Record) error {
	var event, scope string
	var duration slog.Attr
	record.Attrs(func(attr slog.Attr) bool {
		switch attr.Key {
		case eventKey:
			event = attr.Value.String()
		case scopeKey:
			scope = attr.Value.String()
		case durationKey:
			duration = formatDuration(attr)
		}
		return true
	})
	lifecycle := h.human && event != "" && scope != ""
	if !lifecycle && duration.Key == "" {
		return h.Handler.Handle(ctx, record)
	}
	message := record.Message
	if lifecycle {
		message = strings.ReplaceAll(event, "_", " ") + ": " + message
	}
	output := slog.NewRecord(record.Time, record.Level, message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		switch attr.Key {
		case eventKey, operationKey, scopeKey:
			if lifecycle {
				return true
			}
		case durationKey:
			return true
		}
		output.AddAttrs(attr)
		return true
	})
	if duration.Key != "" {
		output.AddAttrs(duration)
	}
	return h.Handler.Handle(ctx, output)
}

func (h *outputHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &outputHandler{Handler: h.Handler.WithAttrs(attrs), human: h.human}
}

func (h *outputHandler) WithGroup(name string) slog.Handler {
	return &outputHandler{Handler: h.Handler.WithGroup(name), human: h.human}
}

func formatDuration(attr slog.Attr) slog.Attr {
	var duration time.Duration
	switch value := attr.Value.Resolve(); value.Kind() {
	case slog.KindDuration:
		duration = value.Duration()
	case slog.KindInt64:
		ms := value.Int64()
		if ms < math.MinInt64/int64(time.Millisecond) || ms > math.MaxInt64/int64(time.Millisecond) {
			return attr
		}
		duration = time.Duration(ms) * time.Millisecond
	default:
		return attr
	}
	if duration == 0 {
		return slog.String(attr.Key, "0ms")
	}
	formatted := duration.String()
	if duration%time.Hour == 0 {
		formatted = strings.TrimSuffix(formatted, "0m0s")
	} else if duration%time.Minute == 0 {
		formatted = strings.TrimSuffix(formatted, "0s")
	}
	return slog.String(attr.Key, formatted)
}
