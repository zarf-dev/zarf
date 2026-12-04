// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package k9s_test

import (
	"io"
	"testing"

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
