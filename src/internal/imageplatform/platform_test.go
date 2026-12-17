// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package imageplatform

import (
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
)

func TestParse_rejectsMalformedDeclarations(t *testing.T) {
	t.Parallel()
	for _, declared := range []string{"", "linux", "amd64", "/amd64", "linux/", "linux/amd64/", "linux/arm/v7/extra", "linux amd64", "linux(10.0)/amd64"} {
		_, err := Parse(declared)
		require.EqualError(t, err, "must have the form os/architecture[/variant]", declared)
	}
}

func TestConstraint_Matches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		declared string
		platform ocispec.Platform
		want     bool
	}{
		{declared: "linux/amd64", platform: ocispec.Platform{OS: "linux", Architecture: "amd64"}, want: true},
		{declared: "linux/x86_64", platform: ocispec.Platform{OS: "linux", Architecture: "amd64"}, want: true},
		{declared: "Linux/AMD64", platform: ocispec.Platform{OS: "linux", Architecture: "amd64"}, want: true},
		{declared: "linux/amd64", platform: ocispec.Platform{OS: "linux", Architecture: "amd64", Variant: "v3"}, want: true},
		{declared: "linux/amd64/v1", platform: ocispec.Platform{OS: "linux", Architecture: "amd64"}, want: true},
		{declared: "linux/amd64/v3", platform: ocispec.Platform{OS: "linux", Architecture: "amd64"}, want: false},
		{declared: "linux/aarch64", platform: ocispec.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}, want: true},
		{declared: "linux/arm64/v8", platform: ocispec.Platform{OS: "linux", Architecture: "arm64"}, want: true},
		{declared: "linux/arm64/v8", platform: ocispec.Platform{OS: "linux", Architecture: "arm64", Variant: "v9"}, want: false},
		{declared: "linux/arm", platform: ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v6"}, want: true},
		{declared: "linux/arm/v7", platform: ocispec.Platform{OS: "linux", Architecture: "arm"}, want: true},
		{declared: "linux/arm/v7", platform: ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v6"}, want: false},
		{declared: "linux/armhf", platform: ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v7"}, want: true},
		{declared: "linux/amd64", platform: ocispec.Platform{OS: "linux", Architecture: "arm64"}, want: false},
		{declared: "linux/armhf", platform: ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v6"}, want: false},
		{declared: "linux/armel", platform: ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v6"}, want: true},
		{declared: "linux/amd64", platform: ocispec.Platform{OS: "windows", Architecture: "amd64"}, want: false},
	}
	for _, tt := range tests {
		c, err := Parse(tt.declared)
		require.NoError(t, err)
		require.Equal(t, tt.want, c.Matches(tt.platform), "%s against %s", tt.declared, Format(tt.platform))
	}
}

func TestConstraint_AppliesTo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		declared string
		arch     string
		want     bool
	}{
		{declared: "linux/amd64", arch: "amd64", want: true},
		{declared: "linux/x86_64", arch: "amd64", want: true},
		{declared: "linux/arm64/v8", arch: "arm64", want: true},
		{declared: "linux/arm64/v9", arch: "arm64", want: true},
		{declared: "linux/arm64", arch: "amd64", want: false},
		{declared: "windows/amd64", arch: "amd64", want: false},
	}
	for _, tt := range tests {
		c, err := Parse(tt.declared)
		require.NoError(t, err)
		require.Equal(t, tt.want, c.AppliesTo(tt.arch), "%s for %s", tt.declared, tt.arch)
	}
}

func TestConstraint_Key(t *testing.T) {
	t.Parallel()
	key := func(declared string) string {
		c, err := Parse(declared)
		require.NoError(t, err)
		return c.Key()
	}
	require.Equal(t, key("linux/amd64"), key("linux/x86_64"))
	require.Equal(t, key("linux/arm/v7"), key("linux/armhf"))
	require.NotEqual(t, key("linux/arm"), key("linux/arm/v7"), "an omitted variant is broader than a declared one")
}

func TestFormat(t *testing.T) {
	t.Parallel()
	require.Equal(t, "linux/amd64", Format(ocispec.Platform{OS: "linux", Architecture: "amd64"}))
	require.Equal(t, "linux/arm/v6", Format(ocispec.Platform{OS: "linux", Architecture: "arm", Variant: "v6"}))
}
