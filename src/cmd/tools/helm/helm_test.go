// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package helm_test

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/kube"

	"github.com/zarf-dev/zarf/src/cmd/tools/helm"
)

func TestNewCommandRunsWithHelmFieldManager(t *testing.T) {
	t.Setenv("HELM_DRIVER", "secret")
	previousManager, previousLogger := kube.ManagedFieldsManager, slog.Default()
	t.Cleanup(func() {
		kube.ManagedFieldsManager = previousManager
		slog.SetDefault(previousLogger)
	})
	kube.ManagedFieldsManager = "zarf"

	var out bytes.Buffer
	cmd, err := helm.NewCommand([]string{"version", "--template", "helm/{{.Version}}"}, &out)
	require.NoError(t, err)
	require.NoError(t, cmd.ExecuteContext(t.Context()))

	require.Equal(t, "helm", kube.ManagedFieldsManager)
	require.Regexp(t, `^helm/v[0-9]`, out.String())
}
