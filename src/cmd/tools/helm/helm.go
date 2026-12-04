// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package helm constructs the embedded Helm command tree.
package helm

import (
	"io"

	"github.com/spf13/cobra"
	helmcmd "helm.sh/helm/v4/pkg/cmd"
	"helm.sh/helm/v4/pkg/kube"
)

// NewCommand returns a Helm root configured with the supplied arguments and output.
func NewCommand(args []string, out io.Writer) (*cobra.Command, error) {
	root, err := helmcmd.NewRootCmd(out, args, helmcmd.SetupLogging)
	if err != nil {
		return nil, err
	}
	root.SetArgs(append([]string{}, args...))
	root.SetOut(out)

	preRun := root.PersistentPreRun
	root.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		kube.ManagedFieldsManager = "helm"
		if preRun != nil {
			preRun(cmd, args)
		}
	}
	return root, nil
}
