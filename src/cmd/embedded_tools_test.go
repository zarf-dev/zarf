// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"k8s.io/cli-runtime/pkg/genericiooptions"
)

func TestEmbeddedToolForwardsContextStreamsAndNativeFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	in := strings.NewReader("input")
	root := &cobra.Command{Use: "zarf"}
	root.SetIn(in)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.PersistentFlags().String("cache", "", "")
	root.PersistentFlags().Bool("no-color", false, "")

	route := newEmbeddedToolCommand("tool", "Test tool", nil, func(args []string, streams genericiooptions.IOStreams) (*cobra.Command, error) {
		require.Equal(t, []string{"--cache", "native", "item"}, args)
		require.Same(t, in, streams.In)
		require.Same(t, &stdout, streams.Out)
		require.Same(t, &stderr, streams.ErrOut)

		native := &cobra.Command{
			Use:         "native",
			Annotations: map[string]string{"native": "value"},
			Example:     "native --cache native item",
			Args:        cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				require.Nil(t, cmd.Parent())
				require.Same(t, t.Context(), cmd.Context())
				require.Equal(t, "value", cmd.Annotations["native"])
				require.Equal(t, "zarf tools tool", cmd.DisplayName())
				require.Contains(t, cmd.Example, "zarf tools tool")
				require.Equal(t, []string{"item"}, args)

				cache, err := cmd.Flags().GetString("cache")
				require.NoError(t, err)
				input, err := io.ReadAll(cmd.InOrStdin())
				require.NoError(t, err)
				cmd.Println(cache, string(input))
				cmd.PrintErrln("native diagnostic")
				return nil
			},
		}
		native.Flags().String("cache", "", "")
		return native, nil
	})
	tools := &cobra.Command{Use: "tools"}
	tools.AddCommand(route)
	root.AddCommand(tools)
	args := []string{"--cache", "zarf", "--no-color", "tools", "tool", "--cache", "native", "item"}

	require.NoError(t, parseEmbeddedToolPrefix(root, args))
	require.NoError(t, root.ExecuteContext(t.Context()))
	require.Equal(t, "native input\n", stdout.String())
	require.Contains(t, stderr.String(), "Remove these flags: --cache, --no-color")
	require.Contains(t, stderr.String(), "native diagnostic")
}

func TestEmbeddedToolFlagDiagnosticsGoToStderr(t *testing.T) {
	for _, command := range []string{"native", "child"} {
		t.Run(command, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			route := newEmbeddedToolCommand("tool", "", nil, func(_ []string, _ genericiooptions.IOStreams) (*cobra.Command, error) {
				printOutput := func(cmd *cobra.Command, _ []string) { cmd.Println("tool output") }
				native := &cobra.Command{Use: "native", Run: printOutput}
				native.AddCommand(&cobra.Command{Use: "child", Run: printOutput})
				native.PersistentFlags().Bool("old", false, "")
				require.NoError(t, native.PersistentFlags().MarkDeprecated("old", "use the new flag"))
				return native, nil
			})
			route.SetOut(&stdout)
			route.SetErr(&stderr)
			args := []string{"--old"}
			if command == "child" {
				args = append([]string{"child"}, args...)
			}
			route.SetArgs(args)

			require.NoError(t, route.ExecuteContext(t.Context()))
			require.Equal(t, "tool output\n", stdout.String())
			require.Contains(t, stderr.String(), "Flag --old has been deprecated")
		})
	}
}

func TestEmbeddedToolWithEmptyArgsUsesNativeRoot(t *testing.T) {
	var stdout bytes.Buffer
	route := newEmbeddedToolCommand("tool", "", nil, func(_ []string, _ genericiooptions.IOStreams) (*cobra.Command, error) {
		return &cobra.Command{
			Use:  "native",
			Args: cobra.NoArgs,
			Run:  func(cmd *cobra.Command, _ []string) { cmd.Println("native root") },
		}, nil
	})
	route.SetArgs([]string{})
	route.SetOut(&stdout)

	require.NoError(t, route.ExecuteContext(t.Context()))
	require.Equal(t, "native root\n", stdout.String())
}

func TestEmbeddedHelmReturnsConstructorError(t *testing.T) {
	previousLogger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	cmd := NewZarfCommand()
	cmd.SetArgs([]string{"tools", "helm", "--color=invalid"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "invalid color mode \"invalid\"")
}

func TestEmbeddedToolRegistration(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"monitor", "info", "--help"}, "zarf tools monitor info"},
		{[]string{"syft", "attest", "--help"}, "zarf tools sbom attest"},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			var stdout bytes.Buffer
			cmd := NewZarfCommand()
			cmd.SetArgs(append([]string{"tools"}, tc.args...))
			cmd.SetOut(&stdout)

			require.NoError(t, cmd.ExecuteContext(t.Context()))
			require.Contains(t, stdout.String(), tc.want)
		})
	}
}

func TestExecuteRejectsInvalidEmbeddedToolPrefix(t *testing.T) {
	previousRoot, previousArgs := rootCmd, os.Args
	t.Cleanup(func() { rootCmd, os.Args = previousRoot, previousArgs })
	rootCmd = &cobra.Command{Use: "zarf"}
	rootCmd.PersistentFlags().Bool("no-color", false, "")
	tools := &cobra.Command{Use: "tools"}
	tools.AddCommand(&cobra.Command{
		Use:         "tool",
		Annotations: map[string]string{embeddedToolRoute: "true"},
		Run:         func(*cobra.Command, []string) { t.Fatal("invalid Zarf flag should prevent tool execution") },
	})
	rootCmd.AddCommand(tools)
	os.Args = []string{"zarf", "--no-color=invalid", "tools", "tool"}

	require.ErrorContains(t, Execute(t.Context()), "invalid argument \"invalid\" for \"--no-color\" flag")
}

func TestRegistryCopyKeepsNativeShorthandWithLeadingZarfFlags(t *testing.T) {
	previousArgs := os.Args
	t.Cleanup(func() { os.Args = previousArgs })
	os.Args = []string{"zarf", "--no-color", "tools", "registry", "copy"}

	root := NewZarfCommand()
	require.NotNil(t, root.PersistentFlags().Lookup("no-color"))
	architecture := root.PersistentFlags().Lookup("architecture")
	require.NotNil(t, architecture)
	require.Empty(t, architecture.Shorthand)
	copyCmd, _, err := root.Find([]string{"tools", "registry", "copy"})
	require.NoError(t, err)
	allTags := copyCmd.Flags().ShorthandLookup("a")
	require.NotNil(t, allTags)
	require.Equal(t, "all-tags", allTags.Name)
}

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
