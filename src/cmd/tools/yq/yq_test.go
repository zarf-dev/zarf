// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package yq_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zarf-dev/zarf/src/cmd/tools/yq"
)

func TestNewCommandEvaluatesExpressionWithoutSubcommand(t *testing.T) {
	input := filepath.Join(t.TempDir(), "input.yaml")
	require.NoError(t, os.WriteFile(input, []byte("name: zarf\n"), 0o600))

	var out bytes.Buffer
	cmd := yq.NewCommand()
	cmd.SetArgs([]string{".name", input})
	cmd.SetOut(&out)

	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Equal(t, "zarf\n", out.String())
}
