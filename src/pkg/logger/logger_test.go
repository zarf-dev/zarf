// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package logger implements a log/slog based logger in Zarf.
package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewWithHandlerFormatsScopedRecords(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	l := NewWithHandler(slog.NewJSONHandler(&output, nil), FormatJSON)
	ctx := WithContext(t.Context(), l)
	operation := Operation{Name: "deployment", Scope: "package", Message: "deploy package"}
	scope := NewScope(ctx, operation, "package", "demo")
	scope.Info(operation.Message, Event(Completed), Duration(3*time.Second))

	var record map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &record))
	require.Equal(t, "completed", record["event"])
	require.Equal(t, "deployment", record["operation"])
	require.Equal(t, "package", record["scope"])
	require.Equal(t, "demo", record["package"])
	require.Equal(t, "3s", record["duration"])
}

func TestConsoleNearestScopeFieldsFirst(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	l, err := NewWithOptions(WithFormat(FormatConsole), WithColor(false), WithDestination(&output))
	require.NoError(t, err)
	ctx := WithContext(t.Context(), l)
	pkg := NewScope(ctx, Operation{Name: "deployment", Scope: "package", Message: "deploy package"}, String("package", "demo"))
	component := NewScope(pkg.Context(), Operation{Name: "deployment", Scope: "component"}, String("component", "app"))
	images := NewScope(component.Context(), Operation{Name: "push", Scope: "images", Message: "push images"})
	imageAttrs := []Attr{String("image", "example.test/app:1")}
	imageCtx := WithAttrs(images.Context(), imageAttrs...)
	From(imageCtx).Info("push images", Event(Progress), String("progress", "2/2"))
	ReportError(ctx, pkg.WrapErr(WrapErr(imageCtx, errors.New("upload failed"))))

	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n"))
	require.Len(t, lines, 2)
	fields := "image=example.test/app:1 component=app package=demo"
	require.Contains(t, string(lines[0]), "progress: push images "+fields+" progress=2/2")
	require.Contains(t, string(lines[1]), "failed: deploy package "+fields)
}

func TestConsoleFormatsEventsWithoutScope(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	l, err := NewWithOptions(WithFormat(FormatConsole), WithColor(false), WithDestination(&output))
	require.NoError(t, err)
	l.Info("verification", Event(Completed), Duration(9*time.Millisecond))

	require.Contains(t, output.String(), "completed: verification duration=9ms")
}

func TestConsoleScopedFieldsPreserveGroups(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	l, err := NewWithOptions(WithFormat(FormatConsole), WithColor(false), WithDestination(&output))
	require.NoError(t, err)

	app := l.With(String("package", "demo")).WithGroup("target").With(String("component", "app"))
	app.With(String("image", "example.test/app:1")).Info("copy image")
	app.Info("component ready")

	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n"))
	require.Len(t, lines, 2)
	require.Contains(t, string(lines[0]), "copy image package=demo target.image=example.test/app:1 target.component=app")
	require.Contains(t, string(lines[1]), "component ready package=demo target.component=app")
}

func TestFormatDuration(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		attr slog.Attr
		want string
	}{
		{Duration(0), "0ms"},
		{Duration(5*time.Millisecond + 100*time.Microsecond), "5ms"},
		{Duration(3 * time.Second), "3s"},
		{Duration(time.Minute), "1m"},
		{Duration(time.Hour), "1h"},
		{Duration(time.Minute + 30*time.Second), "1m30s"},
		{slog.Int("duration", 42), "42ms"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			require.Equal(t, slog.String("duration", tc.want), formatDuration(tc.attr))
		})
	}
}

func TestOperationErrorPropagation(t *testing.T) {
	rootOperation := Operation{Name: "test", Scope: "root", Message: "run root"}
	childOperation := Operation{Name: "test", Scope: "child", Message: "run child"}
	for _, tc := range []struct {
		cause error
		event string
	}{
		{context.Canceled, "cancelled"},
		{context.DeadlineExceeded, "timed_out"},
		{&os.PathError{Op: "open", Path: "manifest.yaml", Err: os.ErrPermission}, "failed"},
	} {
		t.Run(tc.event, func(t *testing.T) {
			var output bytes.Buffer
			l := NewWithHandler(slog.NewJSONHandler(&output, nil), FormatJSON)
			ctx := WithContext(t.Context(), l)
			cleanupErr := errors.New("cleanup failed")
			root := NewScope(ctx, rootOperation, "root", "demo")
			child := NewScope(root.Context(), childOperation, "child", "example")
			err := root.WrapErr(child.WrapErr(errors.Join(fmt.Errorf("apply resources: %w", tc.cause), cleanupErr)))
			require.ErrorIs(t, err, tc.cause)
			require.ErrorIs(t, err, cleanupErr)
			var original *os.PathError
			if errors.As(tc.cause, &original) {
				var pathErr *os.PathError
				require.ErrorAs(t, err, &pathErr)
				require.Same(t, original, pathErr)
			}

			ReportError(ctx, err)
			var record map[string]any
			require.NoError(t, json.Unmarshal(output.Bytes(), &record))
			require.Equal(t, "ERROR", record["level"])
			require.Equal(t, tc.event, record["event"])
			require.Equal(t, "root", record["scope"])
			require.Equal(t, "child", record["failedScope"])
			require.Equal(t, "demo", record["root"])
			require.Equal(t, "example", record["child"])
		})
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		options []Option
	}{
		{name: "defaults"},
		{name: "debug", options: []Option{WithLevel(Debug), WithDestination(io.Discard)}},
		{name: "info", options: []Option{WithLevel(Info)}},
		{name: "warn", options: []Option{WithLevel(Warn)}},
		{name: "error", options: []Option{WithLevel(Error)}},
		{name: "json", options: []Option{WithFormat(FormatJSON)}},
		{name: "empty format", options: []Option{WithFormat("")}},
		{name: "disabled", options: []Option{WithFormat(FormatNone)}},
		{name: "destination", options: []Option{WithDestination(os.Stdout)}},
		{name: "color", options: []Option{WithColor(false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, err := NewWithOptions(tc.options...)
			require.NoError(t, err)
			require.NotNil(t, l)
		})
	}
}

func TestNewErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		option Option
	}{
		{name: "unsupported level", option: WithLevel(3)},
		{name: "unknown format", option: WithFormat("foobar")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, err := NewWithOptions(tc.option)
			require.Error(t, err)
			require.Nil(t, l)
		})
	}
}

func TestLegacyAPI(t *testing.T) {
	// Check the original signature as well as calls with Config.
	require.IsType(t, (func(Config) (*slog.Logger, error))(nil), New)
	var output bytes.Buffer
	cfg := ConfigDefault()
	cfg.Level = Debug
	cfg.Format = FormatJSON
	cfg.Destination = &output
	l, err := New(cfg)
	require.NoError(t, err)
	require.Equal(t, "debug", cfg.Level.String())
	require.Empty(t, output.String())

	previous := Default()
	t.Cleanup(func() { SetDefault(previous) })
	SetDefault(l)
	require.Same(t, l, Default())

	writer := LogWriter{Logger: l, Level: Warn}
	n, err := writer.Write([]byte("legacy output\n"))
	require.NoError(t, err)
	require.Equal(t, len("legacy output\n"), n)
	require.Contains(t, output.String(), `"msg":"legacy output"`)
	require.Contains(t, output.String(), `"level":"WARN"`)
}

func TestWriterAcceptsDisabledWrites(t *testing.T) {
	t.Parallel()
	l, err := NewWithOptions(WithFormat(FormatNone))
	require.NoError(t, err)

	var captured bytes.Buffer
	w := io.MultiWriter(&captured, Writer(l, Info))
	n, err := io.WriteString(w, "command output\n")
	require.NoError(t, err)
	require.Len(t, captured.String(), n)
	require.Equal(t, "command output\n", captured.String())
}

func Test_ParseLevel(t *testing.T) {
	t.Parallel()

	tt := []struct {
		name   string
		s      string
		expect Level
	}{
		{
			name:   "can parse debug",
			s:      "debug",
			expect: Debug,
		},
		{
			name:   "can parse info",
			s:      "Info",
			expect: Info,
		},
		{
			name:   "can parse warn",
			s:      "warn",
			expect: Warn,
		},
		{
			name:   "can parse error",
			s:      "error",
			expect: Error,
		},
		{
			name:   "can handle uppercase",
			s:      "ERROR",
			expect: Error,
		},
		{
			name:   "can handle inconsistent uppercase",
			s:      "errOR",
			expect: Error,
		},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ParseLevel(tc.s)
			require.NoError(t, err)
			require.Equal(t, tc.expect, res)
		})
	}
}

func Test_ParseLevelErrors(t *testing.T) {
	t.Parallel()

	tt := []struct {
		name string
		s    string
	}{
		{
			name: "errors out on unknown level",
			s:    "SUPER-DEBUG-10x-supremE",
		},
		{
			name: "is precise about character variations",
			s:    "érrør",
		},
		{
			name: "does not partial match level",
			s:    "error-info",
		},
		{
			name: "does not partial match level 2",
			s:    "info-error",
		},
		{
			name: "does not partial match level 3",
			s:    "info2",
		},
		{
			name: "rejects level offsets",
			s:    "info+0",
		},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseLevel(tc.s)
			require.Error(t, err)
		})
	}
}

func TestContext(t *testing.T) {
	t.Parallel()

	t.Run("can load a logger from the default key", func(t *testing.T) {
		ctx := WithContext(context.Background(), Default())
		res := From(ctx)
		require.NotNil(t, res)
	})
}
