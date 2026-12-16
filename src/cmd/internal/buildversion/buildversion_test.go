// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package buildversion_test

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zarf-dev/zarf/src/cmd/internal/buildversion"
)

func TestFromInfo(t *testing.T) {
	const modulePath = "example.com/dependency"
	other := &debug.Module{Path: "example.com/other", Version: "v1.0.0"}
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{
			name: "missing build information",
		},
		{
			name: "missing dependency",
			info: &debug.BuildInfo{Deps: []*debug.Module{other}},
		},
		{
			name: "compiled dependency",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				other,
				{Path: modulePath, Version: "v1.2.3"},
			}},
			want: "v1.2.3",
		},
		{
			name: "versioned replacement",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				{
					Path:    modulePath,
					Version: "v1.2.3",
					Replace: &debug.Module{Path: "example.com/fork", Version: "v1.2.4"},
				},
			}},
			want: "v1.2.4",
		},
		{
			name: "local replacement",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				{
					Path:    modulePath,
					Version: "v1.2.3",
					Replace: &debug.Module{Path: "../dependency"},
				},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, buildversion.FromInfo(tc.info, modulePath))
		})
	}
}

func TestModuleReturnsEmptyForMissingDependency(t *testing.T) {
	require.Empty(t, buildversion.Module("example.invalid/missing"))
}
