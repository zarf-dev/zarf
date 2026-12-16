// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package k9s_test

import (
	"io"
	"slices"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/zarf-dev/zarf/src/cmd/tools/k9s"
)

func TestNewCommandResetsFlagsBetweenInvocations(t *testing.T) {
	first, err := k9s.NewCommand()
	require.NoError(t, err)
	first.SetOut(io.Discard)
	first.SetArgs([]string{"--namespace", "first-namespace", "--as-group", "first-group", "--help"})
	require.NoError(t, first.ExecuteContext(t.Context()))

	// Ensure that the flags are marked as changed after the first invocation.
	next, err := k9s.NewCommand()
	require.NoError(t, err)
	require.False(t, next.Flags().Changed("namespace"))
	require.False(t, next.Flags().Changed("as-group"))

	next.SetArgs([]string{"--as-group", "next-group", "--help"})
	require.NoError(t, next.ExecuteContext(t.Context()))
	namespace, err := next.Flags().GetString("namespace")
	require.NoError(t, err)
	require.Empty(t, namespace)
	groups, err := next.Flags().GetStringArray("as-group")
	require.NoError(t, err)
	require.Equal(t, []string{"next-group"}, groups)
}

func TestNewCommandClearsSubcommandFlagsAndCompletion(t *testing.T) {
	cmd, err := k9s.NewCommand()
	require.NoError(t, err)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"version", "--short", "--help"})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	version, _, err := cmd.Find([]string{"version"})
	require.NoError(t, err)
	require.True(t, version.PersistentFlags().Changed("short"))

	cmd.SetArgs([]string{cobra.ShellCompRequestCmd, "version", "--sh"})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	isCompletion := func(child *cobra.Command) bool { return child.Name() == cobra.ShellCompRequestCmd }
	require.True(t, slices.ContainsFunc(cmd.Commands(), isCompletion))

	next, err := k9s.NewCommand()
	require.NoError(t, err)
	require.False(t, slices.ContainsFunc(next.Commands(), isCompletion))
	require.False(t, version.PersistentFlags().Changed("short"))
	short, err := version.PersistentFlags().GetBool("short")
	require.NoError(t, err)
	require.False(t, short)
}

func TestNewCommandReportsInvalidChildFlagDefault(t *testing.T) {
	cmd, err := k9s.NewCommand()
	require.NoError(t, err)
	child := &cobra.Command{Use: "test-child"}
	cmd.AddCommand(child)
	t.Cleanup(func() { cmd.RemoveCommand(child) })
	child.Flags().Bool("enabled", false, "")
	require.NoError(t, child.Flags().Set("enabled", "true"))
	child.Flags().Lookup("enabled").DefValue = "invalid"

	_, err = k9s.NewCommand()
	require.ErrorContains(t, err, "resetting K9s flag enabled")
	require.ErrorContains(t, err, "invalid syntax")
}
