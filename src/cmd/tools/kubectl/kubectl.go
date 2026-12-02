// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package kubectl constructs the embedded kubectl command tree.
package kubectl

import (
	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	kubecmd "k8s.io/kubectl/pkg/cmd"
	"k8s.io/kubectl/pkg/cmd/plugin"

	// Import to initialize client auth plugins.
	_ "k8s.io/client-go/plugin/pkg/client/auth"
)

// NewCommand returns a kubectl root. Plugin lookup uses this tree and the
// supplied arguments. The supplied build version is reported by --version.
func NewCommand(buildVersion string, args []string, streams genericiooptions.IOStreams) *cobra.Command {
	root := kubecmd.NewDefaultKubectlCommandWithArgs(kubecmd.KubectlOptions{
		Arguments:     append([]string{"kubectl"}, args...),
		IOStreams:     streams,
		PluginHandler: kubecmd.NewDefaultPluginHandler(plugin.ValidPluginFilenamePrefixes),
	})
	root.Version = buildVersion
	root.SetArgs(append([]string{}, args...))
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.ErrOut)
	return root
}
