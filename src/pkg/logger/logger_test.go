// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package logger implements a log/slog based logger in Zarf.
package logger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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
	for _, cause := range []error{
		context.Canceled,
		context.DeadlineExceeded,
		&os.PathError{Op: "open", Path: "manifest.yaml", Err: os.ErrPermission},
	} {
		t.Run(cause.Error(), func(t *testing.T) {
			cleanupErr := errors.New("cleanup failed")
			run := func() (err error) {
				ctx, root := Start(context.Background(), rootOperation, "root", "demo")
				defer root.End(&err)
				_, child := Start(ctx, childOperation, "child", "example")
				defer child.End(&err)
				return errors.Join(fmt.Errorf("apply resources: %w", cause), cleanupErr)
			}
			err := run()
			require.ErrorIs(t, err, cause)
			require.ErrorIs(t, err, cleanupErr)
			var original *os.PathError
			if errors.As(cause, &original) {
				var pathErr *os.PathError
				require.ErrorAs(t, err, &pathErr)
				require.Same(t, original, pathErr)
			}
		})
	}
}

func Test_New(t *testing.T) {
	t.Parallel()

	tt := []struct {
		name string
		cfg  Config
	}{
		{
			name: "Empty level, format, and destination are ok",
			cfg:  Config{},
		},
		{
			name: "Default config is ok",
			cfg:  ConfigDefault(),
		},
		{
			name: "Debug logs are ok",
			cfg: Config{
				Level: Debug,
			},
		},
		{
			name: "Info logs are ok",
			cfg: Config{
				Level: Info,
			},
		},
		{
			name: "Warn logs are ok",
			cfg: Config{
				Level: Warn,
			},
		},
		{
			name: "Error logs are ok",
			cfg: Config{
				Level: Error,
			},
		},
		{
			name: "JSON format is supported",
			cfg: Config{
				Format: FormatJSON,
			},
		},
		{
			name: "FormatNone is supported to disable logs",
			cfg: Config{
				Format: FormatNone,
			},
		},
		{
			name: "DestinationNone is supported to disable logs",
			cfg: Config{
				Destination: DestinationNone,
			},
		},
		{
			name: "users can send logs to any io.Writer",
			cfg: Config{
				Destination: os.Stdout,
			},
		},
		{
			name: "color true is ok",
			cfg: Config{
				Color: true,
			},
		},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			res, err := New(tc.cfg)
			require.NoError(t, err)
			require.NotNil(t, res)
		})
	}
}

func Test_NewErrors(t *testing.T) {
	t.Parallel()

	tt := []struct {
		name string
		cfg  Config
	}{
		{
			name: "unsupported log level errors",
			cfg: Config{
				Level: 3,
			},
		},
		{
			name: "wildly unsupported log level errors",
			cfg: Config{
				Level: 42389412389213489,
			},
		},
		{
			name: "unsupported format errors",
			cfg: Config{
				Format: "foobar",
			},
		},
		{
			name: "wildly unsupported format errors",
			cfg: Config{
				Format: "^\\w+([-+.']\\w+)*@\\w+([-.]\\w+)*\\.\\w+([-.]\\w+)*$ lorem ipsum dolor sit amet 243897 )*&($#",
			},
		},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			res, err := New(tc.cfg)
			require.Error(t, err)
			require.Nil(t, res)
		})
	}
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
