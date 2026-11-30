// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericiooptions"

	"github.com/zarf-dev/zarf/src/cmd/internal/kubectl"
	"github.com/zarf-dev/zarf/src/cmd/internal/syft"
	"github.com/zarf-dev/zarf/src/config/lang"
)

// TODO: this is how we have embedded tool versions injected via ldflags, I'm not sure if this is the best approach for managing versions of
// embedded tools. we should probably have a centralized version management system for all embedded tools, or at least a more structured way
// to handle them. Also, there should be guardrails to ensure that the versions are supported, and we should have this consistent across all embedded tools.
// ldflags github.com/zarf-dev/zarf/src/cmd.syftVersion=x.x.x
var syftVersion string

// TODO: should we also have a version variable for kubectl like we do for syft? what about the other tools?
// // ldflags github.com/zarf-dev/zarf/src/cmd.kubectlVersion=x.x.x
// var kubectlVersion string

func newKubectlCommand() *cobra.Command {
	return newEmbeddedToolCommand("kubectl", "kubectl controls the Kubernetes cluster manager", []string{"k"}, kubectl.NewCommand)
}

func newSbomCommand() *cobra.Command {
	return newEmbeddedToolCommand("sbom", lang.CmdToolsSbomShort, []string{"s", "syft"},
		func(_ []string, _ genericiooptions.IOStreams) *cobra.Command {
			return syft.NewCommand(syftVersion)
		})
}

// newEmbeddedToolCommand creates a new Cobra command for an embedded tool.
// this allows the embedded tool to be executed as if it were a standalone command, while still being integrated into the Zarf CLI.
func newEmbeddedToolCommand(name, short string, aliases []string, newRoot func([]string, genericiooptions.IOStreams) *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:     name,
		Short:   short,
		Aliases: aliases,
		// Zarf only finds the route. Cobra leaves the remaining arguments intact,
		// so the tool's own parser decides which flags it accepts.
		DisableFlagParsing: true,
		// The tool's own hooks run during execution of its standalone root.
		PersistentPreRun: func(*cobra.Command, []string) {},
		RunE: func(route *cobra.Command, args []string) error {
			streams := genericiooptions.IOStreams{In: route.InOrStdin(), Out: route.OutOrStdout(), ErrOut: route.ErrOrStderr()}
			// Keep the real root unattached so its commands see only their own
			// ancestors, siblings, and flags when they inspect the command tree.
			root := newRoot(args, streams)
			if root.Annotations == nil {
				root.Annotations = make(map[string]string)
			}
			root.Annotations[cobra.CommandDisplayNameAnnotation] = route.CommandPath()
			ReplaceCommandName(root.Name(), route.CommandPath(), root)

			root.SetIn(streams.In)
			root.SetOut(streams.Out)
			root.SetErr(streams.ErrOut)
			// An empty argument list must not make Cobra fall back to os.Args.
			root.SetArgs(append([]string{}, args...))
			root.SilenceUsage = true
			root.SilenceErrors = true
			return root.ExecuteContext(route.Context())
		},
	}
}
