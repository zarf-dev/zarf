// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package kubectl_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/cli-runtime/pkg/genericiooptions"

	"github.com/zarf-dev/zarf/src/cmd/tools/kubectl"
)

func TestNewCommandVersion(t *testing.T) {
	var out bytes.Buffer
	cmd := kubectl.NewCommand("v9.8.7-example", []string{"--version"}, genericiooptions.IOStreams{Out: &out})

	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Equal(t, "kubectl version v9.8.7-example\n", out.String())
}
