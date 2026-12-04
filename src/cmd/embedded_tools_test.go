// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestParseEmbeddedToolPrefix(t *testing.T) {
	const (
		cacheValueMatchesGroup = "--cache tools tools kubectl version --client"
		toolOwnsSubcommand     = "tools kubectl syft --version"
	)
	cases := map[string]bool{
		"":                               false,
		"version":                        false,
		"--no-color version":             false,
		"tools kubectl version --client": false,
		"-l debug tools kubectl version --client":         false,
		"--no-color t k version --client":                 false,
		cacheValueMatchesGroup:                            false, // The first "tools" is a flag value.
		"--no-color=maybe tools kubectl version --client": true,
		"--unknown=value tools kubectl version --client":  true,
		"tools kubectl version --unknown=value":           false, // The tool owns its flags.
		toolOwnsSubcommand:                                false, // The tool owns its commands.
	}

	for input, wantErr := range cases {
		t.Run(input, func(t *testing.T) {
			root := &cobra.Command{Use: "zarf", Args: cobra.MaximumNArgs(1)}
			root.PersistentFlags().String("cache", "", "")
			root.PersistentFlags().StringP("log-level", "l", "", "")
			root.PersistentFlags().Bool("no-color", false, "")
			tools := &cobra.Command{Use: "tools", Aliases: []string{"t"}, Args: cobra.NoArgs}
			kubectl := newKubectlCommand()
			tools.AddCommand(kubectl, newSbomCommand())
			root.AddCommand(tools, &cobra.Command{Use: "version"})

			args := strings.Fields(input)
			err := parseEmbeddedToolPrefix(root, args)
			if wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			switch input {
			case cacheValueMatchesGroup:
				tool, nativeArgs, prefixEnd := findEmbeddedTool(root, args)
				require.Same(t, kubectl, tool)
				require.Equal(t, []string{"version", "--client"}, nativeArgs)
				require.Equal(t, 2, prefixEnd)
				cache, err := root.PersistentFlags().GetString("cache")
				require.NoError(t, err)
				require.Equal(t, "tools", cache)
			case toolOwnsSubcommand:
				tool, nativeArgs, prefixEnd := findEmbeddedTool(root, args)
				require.Same(t, kubectl, tool)
				require.Equal(t, []string{"syft", "--version"}, nativeArgs)
				require.Zero(t, prefixEnd)
			}
		})
	}
}

func TestEmbeddedKubectlUsesZarfCommandArgsAndOutput(t *testing.T) {
	var out bytes.Buffer
	cmd := NewZarfCommand()
	cmd.SetArgs([]string{"t", "k", "version", "--client", "-o", "json"})
	cmd.SetOut(&out)

	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Contains(t, out.String(), `"clientVersion"`)
}

func TestEmbeddedYQUsesUpstreamHelpExamples(t *testing.T) {
	var out bytes.Buffer
	cmd := NewZarfCommand()
	cmd.SetArgs([]string{"tools", "yq", "--help"})
	cmd.SetOut(&out)

	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Contains(t, out.String(), "cat file.xml | zarf tools yq -p xml")
}
