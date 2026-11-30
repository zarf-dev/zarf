// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedKubectlUsesZarfCommandArgsAndOutput(t *testing.T) {
	var out bytes.Buffer
	cmd := NewZarfCommand()
	cmd.SetArgs([]string{"t", "k", "version", "--client", "-o", "json"})
	cmd.SetOut(&out)

	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Contains(t, out.String(), `"clientVersion"`)
}
