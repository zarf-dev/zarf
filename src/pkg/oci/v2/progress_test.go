// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/stretchr/testify/require"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
)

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

func TestStartReportingWhileActive(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var reports atomic.Int32
		tracker := ociv2.NewTrackedTarget(memory.New(), 1, func(_, _ int64) { reports.Add(1) })
		tracker.StartReporting(t.Context())
		tracker.StartReporting(t.Context())
		defer tracker.StopReporting()

		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Equal(t, int32(1), reports.Load())
	})
}

func TestStopReporting(t *testing.T) {
	t.Parallel()

	tracker := ociv2.NewTrackedTarget(memory.New(), 1, func(_, _ int64) {})

	tracker.StopReporting()
	require.NotPanics(t, func() {
		tracker.StopReporting()
	})
}
