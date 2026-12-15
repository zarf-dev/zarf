// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package logger

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Operation describes domain-owned work. Name identifies the activity, Scope
// identifies its target kind, and Message is its human-readable label.
// The owning package supplies these values; the logger has no operation catalog.
type Operation struct {
	Name    string
	Scope   string
	Message string
}

func (o Operation) label() string {
	if o.Message != "" {
		return o.Message
	}
	return strings.TrimSpace(o.Name + " " + o.Scope)
}

const (
	eventFailed    LifecycleEvent = "failed"
	eventTimedOut  LifecycleEvent = "timed_out"
	eventCancelled LifecycleEvent = "cancelled"
)

// Scope binds an operation and its attributes to diagnostic logs and errors.
type Scope struct {
	*slog.Logger
	ctx context.Context
}

// NewScope binds operation context without emitting a lifecycle event.
func NewScope(ctx context.Context, operation Operation, attrs ...any) *Scope {
	handler := From(ctx).With(attrs...).Handler()
	var inherited []slog.Attr
	if h, ok := handler.(*scopeHandler); ok {
		inherited = h.attrs
		handler = h.Handler
	} else {
		inherited = attributes(attrs...)
	}
	started := time.Now()
	l := slog.New(&scopeHandler{Handler: handler, operation: operation, attrs: inherited, started: started})
	return &Scope{Logger: l, ctx: WithContext(ctx, l)}
}

// With adds identity or phase attributes without creating another operation.
func With(ctx context.Context, attrs ...any) context.Context {
	return WithContext(ctx, From(ctx).With(attrs...))
}

// WithAttrs adds typed fields without creating another operation.
func WithAttrs(ctx context.Context, attrs ...Attr) context.Context {
	handler := From(ctx).Handler().WithAttrs(slices.Clone(attrs))
	return WithContext(ctx, slog.New(handler))
}

// Context propagates this scope and its attributes to nested operations.
func (s *Scope) Context() context.Context { return s.ctx }

// WrapErr preserves this operation's context without reporting the error.
func (s *Scope) WrapErr(err error) error { return WrapErr(s.ctx, err) }

// WrapErr attaches the current operation and phase to a returned error. Its message
// and errors.Is/errors.As identity are retained; child failure identity survives
// additional wrapping by its parents.
func WrapErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	h, ok := From(ctx).Handler().(*scopeHandler)
	if !ok {
		return err
	}
	failedOperation, attrs := h.operation, h.attrs
	var child *operationError
	if errors.As(err, &child) {
		failedOperation, attrs = child.failedOperation, child.attrs
	}
	return &operationError{cause: err, operation: h.operation, failedOperation: failedOperation,
		attrs: attrs, duration: time.Since(h.started)}
}

type operationError struct {
	cause           error
	operation       Operation
	failedOperation Operation
	attrs           []slog.Attr
	duration        time.Duration
}

func (e *operationError) Error() string { return e.cause.Error() }
func (e *operationError) Unwrap() error { return e.cause }

// ReportError renders a terminal failure once, at a command/request/job boundary.
// Callers further up may use the returned status but must not print it again.
func ReportError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	var failure *operationError
	if !errors.As(err, &failure) {
		From(ctx).Error(err.Error())
		return
	}
	e := eventFailed
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		e = eventTimedOut
	case errors.Is(err, context.Canceled):
		e = eventCancelled
	}
	attrs := make([]slog.Attr, 0, len(failure.attrs)+7)
	attrs = append(attrs, failure.attrs...)
	attrs = append(attrs, Event(e), slog.String(operationKey, failure.operation.Name), slog.String(scopeKey, failure.operation.Scope),
		slog.String(failedOperationKey, failure.failedOperation.Name), slog.String(failedScopeKey, failure.failedOperation.Scope),
		Duration(failure.duration), Err(err))
	From(ctx).LogAttrs(ctx, slog.LevelError, failure.operation.label(), attrs...)
}

func attributes(args ...any) []slog.Attr {
	var r slog.Record
	r.Add(args...)
	attrs := make([]slog.Attr, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs = append(attrs, a)
		return true
	})
	return attrs
}

// scopeHandler also covers plain logger.From(ctx).Debug calls in child functions.
type scopeHandler struct {
	slog.Handler
	operation Operation
	attrs     []slog.Attr
	started   time.Time
}

func (h *scopeHandler) Handle(ctx context.Context, r slog.Record) error {
	r = r.Clone()
	r.AddAttrs(slog.String(operationKey, h.operation.Name), slog.String(scopeKey, h.operation.Scope))
	return h.Handler.Handle(ctx, r)
}

func (h *scopeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	bound := slices.Concat(attrs, h.attrs)
	return &scopeHandler{Handler: h.Handler.WithAttrs(attrs), operation: h.operation,
		attrs: bound, started: h.started}
}

func (h *scopeHandler) WithGroup(name string) slog.Handler {
	return &scopeHandler{Handler: h.Handler.WithGroup(name), operation: h.operation, attrs: h.attrs, started: h.started}
}
