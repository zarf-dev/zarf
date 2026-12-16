// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"slices"

	"github.com/spf13/cobra"
)

// setupEmbeddedHelp overrides the default help command to route help requests to embedded tools if applicable.
func setupEmbeddedHelp(root *cobra.Command) {
	root.InitDefaultHelpCmd()
	help, _, err := root.Find([]string{"help"})
	if err != nil {
		return
	}
	help.RunE = func(cmd *cobra.Command, args []string) error {
		if tool, nativeArgs, _ := findEmbeddedTool(root, args); tool != nil {
			return runEmbeddedTopic(cmd, tool, append([]string{"help"}, nativeArgs...))
		}
		help.Run(cmd, args)
		return nil
	}
}

// Let the native Cobra tree emit its own completion candidates and directive.
func routeEmbeddedCompletion(cmd *cobra.Command, args []string) bool {
	if cmd.Name() != cobra.ShellCompRequestCmd || len(args) < 2 {
		return false
	}
	topic, partial := args[:len(args)-1], args[len(args)-1]
	request := []string{cmd.CalledAs()}
	if topic[0] == "help" {
		request = append(request, "help")
		topic = topic[1:]
	}
	tool, nativeArgs, _ := findEmbeddedTool(cmd.Root(), topic)
	if tool == nil {
		return false
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return runEmbeddedTopic(cmd, tool, slices.Concat(request, nativeArgs, []string{partial}))
	}
	return true
}

func runEmbeddedTopic(from, tool *cobra.Command, args []string) error {
	previous := tool.Context()
	tool.SetContext(from.Context())
	defer tool.SetContext(previous)
	return tool.RunE(tool, args)
}
