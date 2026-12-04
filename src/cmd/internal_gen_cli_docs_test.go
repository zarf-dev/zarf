// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"k8s.io/cli-runtime/pkg/genericiooptions"
)

func TestGenCliDocsEmbeddedToolOverview(t *testing.T) {
	t.Chdir(t.TempDir())
	docs := filepath.Join("site", "src", "content", "docs", "commands")
	require.NoError(t, os.MkdirAll(filepath.Dir(docs), 0o755))

	root := &cobra.Command{Use: "zarf"}
	root.PersistentFlags().String("log-level", "", "Zarf log level")
	tools := &cobra.Command{Use: "tools"}
	embedded := newEmbeddedToolCommand("tool", "Embedded tool", nil, func(_ []string, _ genericiooptions.IOStreams) (*cobra.Command, error) {
		t.Fatal("generating docs should not construct the native tool")
		return nil, nil
	})
	registry := &cobra.Command{Use: "registry"}
	registry.PersistentFlags().String("platform", "", "Registry platform")
	registry.AddCommand(&cobra.Command{Use: "copy", Run: func(*cobra.Command, []string) {}})
	archiver := &cobra.Command{Use: "archiver"}
	archiver.AddCommand(&cobra.Command{Use: "compress", Run: func(*cobra.Command, []string) {}})
	tools.AddCommand(embedded, registry, archiver)
	root.AddCommand(tools, &cobra.Command{Use: "status", Run: func(*cobra.Command, []string) {}})

	require.NoError(t, newInternalGenCliDocsCommand(root).RunE(nil, nil))

	overview, err := os.ReadFile(filepath.Join(docs, "zarf_tools_tool.md"))
	require.NoError(t, err)
	require.Contains(t, string(overview), "Run `zarf tools tool --help`")
	require.NotContains(t, string(overview), "--log-level")
	registryPage, err := os.ReadFile(filepath.Join(docs, "zarf_tools_registry_copy.md"))
	require.NoError(t, err)
	require.Contains(t, string(registryPage), "--platform")
	require.NotContains(t, string(registryPage), "--log-level")
	archiverPage, err := os.ReadFile(filepath.Join(docs, "zarf_tools_archiver_compress.md"))
	require.NoError(t, err)
	require.Contains(t, string(archiverPage), "--log-level")
}
