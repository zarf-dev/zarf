// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedToolRoots(t *testing.T) {
	t.Parallel()

	t.Run("Syft describes its configuration", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "tools", "sbom", "config")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "parallelism:")
	})

	t.Run("kubectl help shows native flags", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "tools", "k", "get", "pods", "-l", "app=demo", "--help")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "zarf tools kubectl get")
		require.Contains(t, stdout, "--selector")
		require.NotContains(t, stdout, "--no-color")
	})

	t.Run("kubectl rejects Zarf flags", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"--no-color", "tools", "kubectl", "version", "--client"},
			{"tools", "--no-color", "kubectl", "version", "--client"},
			{"tools", "kubectl", "version", "--client", "--no-color"},
		} {
			_, stderr, err := e2e.Zarf(t, args...)
			require.Error(t, err, "%q", args)
			require.Contains(t, stderr, "unknown flag: --no-color", "%q", args)
		}
	})

	t.Run("Zarf tool retains Zarf flags", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "--no-color", "tools", "download-init", "--help")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "--architecture")
		require.Contains(t, stdout, "--no-color")
	})
}
