// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
)

func TestParseReferencePreservesTagAndDigest(t *testing.T) {
	t.Parallel()

	pinned := digest.FromString("manifest").String()
	address := "registry.example.com/team/package:release@" + pinned
	ref, err := ociv2.ParseReference("oci://" + address)

	require.NoError(t, err)
	require.Equal(t, "registry.example.com", ref.Registry)
	require.Equal(t, "team/package", ref.Repository)
	require.Equal(t, "release", ref.Tag)
	require.Equal(t, pinned, ref.Digest)
	require.Equal(t, pinned, ref.GetReference())
	require.Equal(t, address, ref.String())
}
