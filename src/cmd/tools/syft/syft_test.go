// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package syft

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIdentificationVersion(t *testing.T) {
	info := &debug.BuildInfo{Deps: []*debug.Module{
		{Path: "github.com/anchore/clio", Version: "v1.0.0"},
		{Path: "github.com/anchore/syft", Version: "v1.2.3"},
	}}

	id := identification(info)
	require.Equal(t, "syft", id.Name)
	require.Equal(t, "v1.2.3", id.Version)
}
