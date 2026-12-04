// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package syft

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIdentificationVersion(t *testing.T) {
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{
			name: "missing build information",
			info: nil,
			want: "",
		},
		{
			name: "missing Syft module",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				{Path: "github.com/anchore/clio", Version: "v1.0.0"},
			}},
			want: "",
		},
		{
			name: "compiled Syft module",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				{Path: "github.com/anchore/clio", Version: "v1.0.0"},
				{Path: "github.com/anchore/syft", Version: "v1.2.3"},
			}},
			want: "v1.2.3",
		},
		{
			name: "versioned replacement",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				{
					Path:    "github.com/anchore/syft",
					Version: "v1.2.3",
					Replace: &debug.Module{Path: "github.com/example/syft", Version: "v1.2.4"},
				},
			}},
			want: "v1.2.4",
		},
		{
			name: "local replacement",
			info: &debug.BuildInfo{Deps: []*debug.Module{
				{
					Path:    "github.com/anchore/syft",
					Version: "v1.2.3",
					Replace: &debug.Module{Path: "../syft"},
				},
			}},
			want: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, identification(tc.info).Version)
		})
	}
}
