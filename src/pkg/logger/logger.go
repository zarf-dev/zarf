// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package logger implements a log/slog based logger in Zarf.
package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/phsym/console-slog"

	"github.com/golang-cz/devslog"
)

var discardLogger = slog.New(slog.DiscardHandler)

var defaultLogger = func() *Logger {
	l, err := New()
	if err != nil {
		panic(err)
	}
	return l
}()

// Logger is the structured logger used by Zarf.
type Logger = slog.Logger

// Level is a standard slog level.
type Level = slog.Level

// Standard slog levels exposed for existing callers.
const (
	Debug = slog.LevelDebug
	Info  = slog.LevelInfo
	Warn  = slog.LevelWarn
	Error = slog.LevelError
)

func validLevel(level slog.Level) bool {
	switch level {
	case slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError:
		return true
	default:
		return false
	}
}

// ParseLevel parses one of Zarf's supported log level names.
func ParseLevel(s string) (Level, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(s)); err != nil || !strings.EqualFold(s, level.String()) {
		return 0, fmt.Errorf("invalid log level: %s", strings.ToLower(s))
	}
	return level, nil
}

// Format declares the kind of logging handler to use. An empty format disables output.
type Format string

// ToLower takes a Format string and converts it to lowercase for case-agnostic validation. Users shouldn't have to care
// about "json" vs. "JSON" for example - they should both work.
func (f Format) ToLower() Format {
	return Format(strings.ToLower(string(f)))
}

var (
	// FormatJSON uses the standard slog JSONHandler
	FormatJSON Format = "json"
	// FormatConsole uses console-slog to provide prettier colorful messages
	FormatConsole Format = "console"
	// FormatDev uses a verbose and pretty printing devslog handler
	FormatDev Format = "dev"
	// FormatNone disables log output
	FormatNone Format = "none"
)

type settings struct {
	level       Level
	format      Format
	destination io.Writer
	color       bool
}

// Option configures one logger at construction time.
type Option func(*settings)

// WithLevel sets the minimum log level.
func WithLevel(level Level) Option {
	return func(cfg *settings) { cfg.level = level }
}

// WithFormat selects the output format.
func WithFormat(format Format) Option {
	return func(cfg *settings) { cfg.format = format }
}

// WithDestination sets the output writer. A nil writer uses stderr.
func WithDestination(destination io.Writer) Option {
	return func(cfg *settings) { cfg.destination = destination }
}

// WithColor controls color in human-readable formats.
func WithColor(color bool) Option {
	return func(cfg *settings) { cfg.color = color }
}

// New creates a logger. The default is color console output at info level on stderr.
func New(options ...Option) (*Logger, error) {
	cfg := settings{format: FormatConsole, color: true}
	for _, option := range options {
		option(&cfg)
	}
	if cfg.destination == nil {
		cfg.destination = os.Stderr
	}

	// Check that we have a valid log level.
	if !validLevel(cfg.level) {
		return nil, fmt.Errorf("unsupported log level: %d", cfg.level)
	}

	opts := slog.HandlerOptions{
		Level: cfg.level,
	}

	format := cfg.format.ToLower()
	var handler slog.Handler
	switch format {
	case FormatConsole:
		handler = console.NewHandler(cfg.destination, &console.HandlerOptions{
			Level:   opts.Level,
			NoColor: !cfg.color,
		})
	case FormatJSON:
		handler = slog.NewJSONHandler(cfg.destination, &opts)
	case FormatDev:
		opts.AddSource = true
		handler = devslog.NewHandler(cfg.destination, &devslog.Options{
			HandlerOptions:  &opts,
			NewLineAfterLog: true,
			NoColor:         !cfg.color,
		})
	case "", FormatNone:
		return discardLogger, nil
	default:
		return nil, fmt.Errorf("unsupported log format: %s", cfg.format)
	}

	l := NewWithHandler(handler, format)
	destination := "unknown"
	switch cfg.destination {
	case os.Stderr:
		destination = "os.Stderr"
	case io.Discard:
		destination = "io.Discard"
	}
	l.Debug("logger successfully initialized", slog.Group("cfg",
		slog.String("level", strings.ToLower(cfg.level.String())),
		slog.String("format", string(format)),
		slog.String("destination", destination),
		slog.Bool("color", cfg.color),
	))
	return l, nil
}

// NewWithHandler wraps a backend with Zarf's output conventions. The handler controls filtering and output.
// The format selects human-readable lifecycle messages for console and dev output.
func NewWithHandler(handler slog.Handler, format Format) *slog.Logger {
	format = format.ToLower()
	human := format == FormatConsole || format == FormatDev
	return slog.New(&outputHandler{Handler: handler, human: human})
}

// ctxKey provides a location to store a logger in a context.
type ctxKey struct{}

// defaultCtxKey provides a key instance to get a logger from context
var defaultCtxKey = ctxKey{}

// WithContext takes a context.Context and a *slog.Logger, storing it on the key
func WithContext(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, defaultCtxKey, logger)
}

// From takes a context and reads out a *slog.Logger. If From does not find a value it will return a discarding logger
// similar to log-format "none".
func From(ctx context.Context) *slog.Logger {
	if ctx != nil {
		if l, ok := ctx.Value(defaultCtxKey).(*slog.Logger); ok && l != nil {
			return l
		}
	}
	return discardLogger
}

// Default returns Zarf's startup and library fallback logger.
func Default() *Logger {
	return defaultLogger
}

// Writer forwards text to l at the given level. It accepts writes even when that level is disabled.
func Writer(l *Logger, level Level) io.Writer {
	if !validLevel(level) {
		level = Debug
	}
	return &logWriter{logger: l, level: level}
}

type logWriter struct {
	logger *Logger
	level  Level
}

func (w *logWriter) Write(p []byte) (n int, err error) {
	msg := strings.TrimSpace(string(p))
	if msg == "" {
		return len(p), nil
	}

	w.logger.Log(context.Background(), w.level, msg)

	return len(p), nil
}
