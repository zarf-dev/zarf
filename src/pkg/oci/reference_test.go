// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci"
)

func TestParseReference(t *testing.T) {
	t.Parallel()

	const name = "docker.io/team/package"
	digest := "sha256:" + strings.Repeat("1", 64)
	tests := []struct {
		input  string
		tag    string
		digest string
		want   string
	}{
		{input: name, want: name},
		{input: "oci://" + name + ":v1", tag: "v1", want: name + ":v1"},
		{input: name + "@" + digest, digest: digest, want: name + "@" + digest},
		{input: name + ":v1@" + digest, tag: "v1", digest: digest, want: name + ":v1@" + digest},
		{input: "https://DOCKER.IO/team/package:v1@" + digest, tag: "v1", digest: digest, want: name + ":v1@" + digest},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()
			ref, err := oci.ParseReference(tt.input)
			require.NoError(t, err)
			require.NoError(t, ref.Validate())
			require.Equal(t, oci.Reference{Registry: "docker.io", Repository: "team/package", Tag: tt.tag, Digest: tt.digest}, ref)
			wantSelector := tt.tag
			if tt.digest != "" {
				wantSelector = tt.digest
			}
			require.Equal(t, wantSelector, ref.GetReference())
			require.Equal(t, tt.want, ref.String())
		})
	}
}

func TestParseReference_invalid(t *testing.T) {
	t.Parallel()

	digest := "sha256:" + strings.Repeat("1", 64)
	for _, input := range []string{
		"oci://docker.io/team/package@sha256:invalid",
		"docker.io/team/package:invalid tag@" + digest,
		"docker.io/team/package@",
		"docker.io/team/package:",
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			_, err := oci.ParseReference(input)
			require.ErrorIs(t, err, oci.ErrInvalidReference)
		})
	}
}
