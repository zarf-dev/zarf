// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package kubectl_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/cli-runtime/pkg/genericiooptions"

	"github.com/zarf-dev/zarf/src/cmd/tools/kubectl"
)

func TestNewCommandReadsExplicitKubeconfig(t *testing.T) {
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\ncurrent-context: embedded\n"), 0o600))

	var out bytes.Buffer
	cmd := kubectl.NewCommand(
		[]string{"config", "current-context", "--kubeconfig", kubeconfig},
		genericiooptions.IOStreams{Out: &out},
	)

	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Equal(t, "embedded\n", out.String())
}
