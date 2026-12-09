// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"bytes"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/stretchr/testify/require"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
)

func TestWithCopyProgressRejectsNegativeTotal(t *testing.T) {
	t.Parallel()

	started := false
	err := ociv2.WithCopyProgress(t.Context(), memory.New(), -1, nil, func(oras.Target) error {
		started = true
		return nil
	})
	require.ErrorContains(t, err, "total bytes cannot be negative")
	require.False(t, started)
}

func TestDefaultReportSkipsZeroTotal(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	report := ociv2.DefaultReport(slog.New(slog.NewTextHandler(&output, nil)), "copy progress", "test")
	report(0, 0)
	require.Empty(t, output.String())

	report(1, 2)
	require.Contains(t, output.String(), "complete=50.0%")
}

func TestStartReportingWithNilReporter(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tracker := ociv2.NewTrackedTarget(memory.New(), 1, nil)
		tracker.StartReporting(t.Context())
		defer tracker.StopReporting()

		time.Sleep(5 * time.Second)
		synctest.Wait()
	})
}

func TestReportingLifecycle(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var reports atomic.Int32
		tracker := ociv2.NewTrackedTarget(memory.New(), 1, func(_, _ int64) { reports.Add(1) })
		tracker.StartReporting(t.Context())
		tracker.StartReporting(t.Context())

		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Equal(t, int32(1), reports.Load())

		tracker.StopReporting()
		tracker.StopReporting()

		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Equal(t, int32(1), reports.Load())
	})
}
