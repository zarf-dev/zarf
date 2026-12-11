// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"bytes"
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestSetupEmbeddedHelp(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         []string
		wantToolArgs []string
		wantOutput   string
	}{
		{
			name:         "forwards help for an embedded subcommand",
			args:         []string{"help", "t", "k", "version"},
			wantToolArgs: []string{"help", "version"},
			wantOutput:   "Embedded version help",
		},
		{
			name:       "keeps Cobra help for a Zarf command",
			args:       []string{"help", "tools", "status"},
			wantOutput: "Show Zarf status",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			var forwardedArgs []string
			root := &cobra.Command{Use: "zarf"}
			tools := &cobra.Command{Use: "tools", Aliases: []string{"t"}}
			tools.AddCommand(
				&cobra.Command{
					Use:   "status",
					Short: "Show Zarf status",
					Run: func(*cobra.Command, []string) {
						t.Fatal("help should not execute the status command")
					},
				},
				&cobra.Command{
					Use:         "kubectl",
					Aliases:     []string{"k"},
					Annotations: map[string]string{embeddedToolRoute: "true"},
					RunE: func(cmd *cobra.Command, args []string) error {
						forwardedArgs = args
						cmd.Println("Embedded version help")
						return nil
					},
				},
			)
			root.AddCommand(tools)
			setupEmbeddedHelp(root)
			root.SetOut(&out)
			root.SetArgs(tc.args)

			require.NoError(t, root.ExecuteContext(t.Context()))
			require.Equal(t, tc.wantToolArgs, forwardedArgs)
			require.Contains(t, out.String(), tc.wantOutput)
		})
	}
}

func TestSetupEmbeddedHelpPreservesCustomHelpCommand(t *testing.T) {
	var out bytes.Buffer
	root := &cobra.Command{Use: "zarf"}
	root.AddCommand(&cobra.Command{Use: "status", Run: func(*cobra.Command, []string) {}})
	root.SetHelpCommand(&cobra.Command{
		Use: "guide",
		Run: func(cmd *cobra.Command, _ []string) { cmd.Println("Custom help") },
	})
	root.SetOut(&out)
	root.SetArgs([]string{"guide"})
	setupEmbeddedHelp(root)

	require.NoError(t, root.ExecuteContext(t.Context()))
	require.Equal(t, "Custom help\n", out.String())
}

func TestPreRunRoutesEmbeddedCompletionBeforeSetup(t *testing.T) {
	previousFeatures := features
	t.Cleanup(func() { features = previousFeatures })
	features = map[string]string{"axolotl-mode": "invalid"}
	require.Error(t, setupFeatures(features))

	root := &cobra.Command{Use: "zarf", PersistentPreRunE: preRun}
	tools := &cobra.Command{Use: "tools"}
	var forwardedArgs []string
	tools.AddCommand(&cobra.Command{
		Use:         "tool",
		Annotations: map[string]string{embeddedToolRoute: "true"},
		RunE: func(_ *cobra.Command, args []string) error {
			forwardedArgs = args
			return nil
		},
	})
	root.AddCommand(tools)
	root.SetArgs([]string{cobra.ShellCompRequestCmd, "tools", "tool", "ver"})

	require.NoError(t, root.ExecuteContext(t.Context()))
	require.Equal(t, []string{cobra.ShellCompRequestCmd, "ver"}, forwardedArgs)
}

func TestRouteEmbeddedCompletion(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         []string
		wantToolArgs []string
	}{
		{
			name:         "forwards the partial flag",
			args:         []string{cobra.ShellCompRequestCmd, "tools", "kubectl", "version", "--cl"},
			wantToolArgs: []string{cobra.ShellCompRequestCmd, "version", "--cl"},
		},
		{
			name:         "preserves the completion alias and empty partial",
			args:         []string{cobra.ShellCompNoDescRequestCmd, "t", "k", "version", ""},
			wantToolArgs: []string{cobra.ShellCompNoDescRequestCmd, "version", ""},
		},
		{
			name:         "forwards help completion",
			args:         []string{cobra.ShellCompNoDescRequestCmd, "help", "tools", "kubectl", "ver"},
			wantToolArgs: []string{cobra.ShellCompNoDescRequestCmd, "help", "ver"},
		},
		{
			name: "leaves Zarf-owned completion with Cobra",
			args: []string{cobra.ShellCompRequestCmd, "tools", "status", ""},
		},
		{
			name: "leaves completion without a topic with Cobra",
			args: []string{cobra.ShellCompRequestCmd, ""},
		},
		{
			name: "ignores commands other than completion",
			args: []string{"status", "tools", "kubectl", "version"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var routed bool
			root := &cobra.Command{
				Use: "zarf",
				PersistentPreRun: func(cmd *cobra.Command, args []string) {
					routed = routeEmbeddedCompletion(cmd, args)
				},
			}
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			root.SetArgs(tc.args)
			root.AddCommand(&cobra.Command{Use: "status", Run: func(*cobra.Command, []string) {}})

			var forwardedArgs []string
			tools := &cobra.Command{Use: "tools", Aliases: []string{"t"}}
			tools.AddCommand(
				&cobra.Command{Use: "status", Run: func(*cobra.Command, []string) {}},
				&cobra.Command{
					Use:         "kubectl",
					Aliases:     []string{"k"},
					Annotations: map[string]string{embeddedToolRoute: "true"},
					RunE: func(_ *cobra.Command, args []string) error {
						forwardedArgs = args
						return nil
					},
				},
			)
			root.AddCommand(tools)

			require.NoError(t, root.ExecuteContext(t.Context()))
			require.Equal(t, tc.wantToolArgs != nil, routed)
			require.Equal(t, tc.wantToolArgs, forwardedArgs)
		})
	}
}
