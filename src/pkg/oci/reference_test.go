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
		input    string
		selector string
		tag      string
		want     string
	}{
		{input: name, want: name},
		{input: "oci://" + name + ":v1", selector: "v1", tag: "v1", want: name + ":v1"},
		{input: name + ":" + "v1@" + digest, selector: digest, want: name + "@" + digest},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()
			ref, err := oci.ParseReference(tt.input)
			require.NoError(t, err)
			require.NoError(t, ref.Validate())
			require.Equal(t, oci.Reference{Registry: "docker.io", Repository: "team/package", Selector: tt.selector}, ref)
			require.Equal(t, tt.tag, ref.Tag())
			require.Equal(t, tt.want, ref.String())
		})
	}
}

func TestParseReference_invalid(t *testing.T) {
	t.Parallel()

	_, err := oci.ParseReference("oci://docker.io/team/package@sha256:invalid")
	require.ErrorIs(t, err, oci.ErrInvalidReference)
}
