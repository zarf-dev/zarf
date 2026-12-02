// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	kubeversion "k8s.io/component-base/version"

	"github.com/zarf-dev/zarf/src/cmd/tools/kubectl"
	"github.com/zarf-dev/zarf/src/cmd/tools/syft"
	"github.com/zarf-dev/zarf/src/config/lang"
)

// ldflags github.com/zarf-dev/zarf/src/cmd.syftVersion=x.x.x
var syftVersion string

const embeddedToolRoute = "zarf.dev/embedded-tool-route"

func newKubectlCommand() *cobra.Command {
	return newEmbeddedToolCommand("kubectl", "kubectl controls the Kubernetes cluster manager", []string{"k"},
		func(args []string, streams genericiooptions.IOStreams) *cobra.Command {
			return kubectl.NewCommand(kubeversion.Get().GitVersion, args, streams)
		})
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
		Use:         name,
		Short:       short,
		Aliases:     aliases,
		Annotations: map[string]string{embeddedToolRoute: "true"},
		// After Zarf resolves the route, forward the remaining arguments intact
		// so the tool's own parser decides which flags it accepts.
		DisableFlagParsing: true,
		// Report only global flags the user supplied and Cobra parsed.
		PersistentPreRun: func(route *cobra.Command, _ []string) {
			var ignored []string
			route.Root().PersistentFlags().VisitAll(func(flag *pflag.Flag) {
				if flag.Changed {
					ignored = append(ignored, "--"+flag.Name)
				}
			})
			if len(ignored) > 0 {
				route.PrintErrf("Warning: Zarf global flags are deprecated and ignored for embedded tools. Remove these flags: %s\n", strings.Join(ignored, ", "))
			}
		},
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

// Parse only the prefix before "tools". The wrapper must receive every argument
// after that boundary so it can leave them to the selected tool.
func parseEmbeddedToolPrefix(root *cobra.Command, args []string) error {
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") {
		return nil
	}
	tool, _, err := root.Find(args)
	if err != nil || tool.Annotations[embeddedToolRoute] != "true" {
		return nil
	}

	group := tool.Parent()
	for i, arg := range args {
		if arg != group.Name() && !group.HasAlias(arg) {
			continue
		}
		// Cobra distinguishes the group name from a flag value with the same text.
		if found, _, err := root.Find(args[:i+1]); err == nil && found == group {
			if err := root.ParseFlags(args[:i]); err != nil {
				return err
			}
			root.SetArgs(args[i:])
			break
		}
	}
	return nil
}
