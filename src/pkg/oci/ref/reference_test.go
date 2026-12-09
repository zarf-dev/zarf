// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociref_test

import (
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/stretchr/testify/require"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
)

func TestParseReferencePreservesTagAndDigest(t *testing.T) {
	t.Parallel()

	pinned := digest.FromString("manifest").String()
	address := "registry.example.com/team/package:release@" + pinned
	ref, err := ociref.Parse("oci://" + address)

	require.NoError(t, err)
	require.Equal(t, "registry.example.com", ref.Registry)
	require.Equal(t, "team/package", ref.Repository)
	require.Equal(t, "release", ref.Tag)
	require.Equal(t, pinned, ref.Digest)
	require.Equal(t, pinned, ref.GetReference())
	require.Equal(t, address, ref.String())
}

func TestParseRegistryHost(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		input    string
		registry string
		host     string
	}{
		{"https://Docker.IO/library/alpine", "docker.io", "registry-1.docker.io"},
		{"http://[::1]:5000/team/package", "[::1]:5000", "[::1]:5000"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			ref, err := ociref.Parse(tc.input)
			require.NoError(t, err)
			require.Equal(t, tc.registry, ref.Registry)
			require.Equal(t, tc.host, ref.Host())
		})
	}
}

func TestParseRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		"registry.example.com",
		"registry.example.com/team/Package",
		"registry.example.com/team/package:",
		"registry.example.com/team/package@",
		"registry.example.com/team/package@sha256:123",
	} {
		t.Run(input, func(t *testing.T) {
			_, err := ociref.Parse(input)
			require.ErrorIs(t, err, errdef.ErrInvalidReference)
		})
	}
}

func TestRegistryOnlyReference(t *testing.T) {
	t.Parallel()

	ref := ociref.Reference{Registry: "localhost:5000"}
	namespace, err := ociref.ParseNamespace("oci://LOCALHOST:5000/")
	require.NoError(t, err)
	require.Equal(t, ociref.Namespace{Registry: ref.Registry}, namespace)
	require.ErrorIs(t, ref.Validate(), errdef.ErrInvalidReference)
	require.Equal(t, "localhost:5000", ref.String())
}

func TestParseNamespaceNestedPath(t *testing.T) {
	t.Parallel()

	namespace, err := ociref.ParseNamespace("https://Example.com/team/project/")
	require.NoError(t, err)
	require.Equal(t, ociref.Namespace{Registry: "example.com", Path: "team/project"}, namespace)
	require.Equal(t, "example.com/team/project", namespace.String())
}

func TestParseNamespaceRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		"example.com/team:release",
		"example.com/team@" + digest.FromString("manifest").String(),
		"example.com/team//",
		"example.com/team/../other",
	} {
		t.Run(input, func(t *testing.T) {
			_, err := ociref.ParseNamespace(input)
			require.ErrorIs(t, err, errdef.ErrInvalidReference)
		})
	}
}
