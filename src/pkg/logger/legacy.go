// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package logger

import (
	"io"
	"log/slog"
	"os"
)

// TODO: Keep this compatibility API through v1.5.0 if the deprecation is
// announced in v1.2.0. The earliest removal is v1.6.0 under DEPRECATION_POLICY.md.
// If the announcing minor changes, update the removal release accordingly.

// Destination is the writer for a logger.
//
// Deprecated: Use io.Writer with WithDestination.
type Destination io.Writer

var (
	// DestinationDefault is the default log destination.
	//
	// Deprecated: Omit WithDestination for stderr.
	DestinationDefault Destination = os.Stderr

	// DestinationNone discards log output.
	//
	// Deprecated: Use FormatNone or io.Discard.
	DestinationNone Destination = io.Discard
)

// Color controls color in human-readable logs.
//
// Deprecated: Pass a bool to WithColor.
type Color bool

// Config contains logger settings.
//
// Deprecated: Use NewWithOptions.
type Config struct {
	Level
	Format
	Destination
	Color
}

// LogValue renders the legacy logger configuration.
func (c Config) LogValue() slog.Value {
	destination := "unknown"
	switch c.Destination {
	case DestinationDefault:
		destination = "os.Stderr"
	case DestinationNone:
		destination = "io.Discard"
	}
	return slog.GroupValue(
		slog.String("level", c.Level.String()),
		slog.Any("format", c.Format),
		slog.String("destination", destination),
		slog.Bool("color", bool(c.Color)),
	)
}

// ConfigDefault returns the legacy logger defaults.
//
// Deprecated: Use NewWithOptions without options.
func ConfigDefault() Config {
	return Config{Level: Info, Format: FormatConsole, Destination: DestinationDefault, Color: true}
}

// New creates a logger using the legacy configuration.
//
// Deprecated: Use NewWithOptions.
func New(cfg Config) (*Logger, error) {
	if cfg.Destination == nil {
		cfg.Destination = DestinationDefault
	}
	if validLevel(cfg.Level) && (cfg.Format == "" || cfg.Format.ToLower() == FormatNone) {
		return slog.New(slog.NewTextHandler(DestinationNone, nil)), nil
	}
	return newLogger(settings{level: cfg.Level, format: cfg.Format, destination: cfg.Destination, color: bool(cfg.Color)}, false)
}

// SetDefault replaces the logger returned by Default.
//
// Deprecated: Pass a logger explicitly through WithContext or the consumer's logger option.
func SetDefault(l *Logger) {
	defaultLogger.Store(l)
}

// LogWriter forwards writes to a logger.
//
// Deprecated: Use Writer.
type LogWriter struct {
	Logger *Logger
	Level  Level
}

// Write forwards text at the configured level.
func (w *LogWriter) Write(p []byte) (int, error) {
	level := w.Level
	if !validLevel(level) {
		level = Debug
	}
	return (&logWriter{logger: w.Logger, level: level}).Write(p)
}
