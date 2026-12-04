// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"testing"

	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
)

func TestStopReporting(t *testing.T) {
	t.Parallel()

	tracker := ociv2.NewTrackedTarget(memory.New(), 1, func(_, _ int64) {})

	tracker.StopReporting()
	require.NotPanics(t, func() {
		tracker.StopReporting()
	})
}
