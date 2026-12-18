// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package format_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/internal/format"
)

func TestParseBytes(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		value string
		bytes int64
	}{
		{value: "0"},
		{value: "-1", bytes: -1},
		{value: "01000", bytes: 1_000},
		{value: "8388608", bytes: 8 << 20},
		{value: "8388608B", bytes: 8 << 20},
		{value: "1kB", bytes: 1_000},
		{value: "1KB", bytes: 1_000},
		{value: "8MB", bytes: 8_000_000},
		{value: "1EB", bytes: 1_000_000_000_000_000_000},
		{value: "1KiB", bytes: 1 << 10},
		{value: "8MiB", bytes: 8 << 20},
		{value: "8.5MiB", bytes: 8_912_896},
		{value: "1EiB", bytes: 1 << 60},
		{value: "01000Mi", bytes: 1_000 << 20},
		{value: "8Mi", bytes: 8 << 20},
		{value: "8.5Mi", bytes: 8_912_896},
		{value: "1k", bytes: 1_000},
		{value: "8M", bytes: 8_000_000},
		{value: "-9223372036854775808", bytes: math.MinInt64},
		{value: "9223372036854775807", bytes: math.MaxInt64},
		{value: "-9223372036854775808B", bytes: math.MinInt64},
		{value: "9223372036854775807B", bytes: math.MaxInt64},
	} {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()
			bytes, err := format.ParseBytes(tt.value)
			require.NoError(t, err)
			require.Equal(t, tt.bytes, bytes)
		})
	}
}

func TestParseBytes_invalid(t *testing.T) {
	t.Parallel()

	for _, value := range []string{
		"", "Mi", "8m", "0.5", "1e999999999", "8X", "8Ei", "-9Ei", "9223372036854775808",
		"8miB", "1000mB", "0.5B", "1e6B", "8EiB", "9223372036854775808B",
	} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			_, err := format.ParseBytes(value)
			require.Error(t, err)
		})
	}
}
