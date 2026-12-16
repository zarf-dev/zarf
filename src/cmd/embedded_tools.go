// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"io"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/cli-runtime/pkg/genericiooptions"

	"github.com/zarf-dev/zarf/src/cmd/tools/helm"
	"github.com/zarf-dev/zarf/src/cmd/tools/k9s"
	"github.com/zarf-dev/zarf/src/cmd/tools/kubectl"
	"github.com/zarf-dev/zarf/src/cmd/tools/syft"
	"github.com/zarf-dev/zarf/src/cmd/tools/yq"
	"github.com/zarf-dev/zarf/src/config/lang"
)

const embeddedToolRoute = "zarf.dev/embedded-tool-route"

// Upstream tools can share process-wide Cobra hooks and options.
var embeddedToolMu sync.Mutex

func newHelmCommand() *cobra.Command {
	return newEmbeddedToolCommand("helm", "The Helm package manager for Kubernetes.", nil,
		func(args []string, streams genericiooptions.IOStreams) (*cobra.Command, error) {
			return helm.NewCommand(args, streams.Out)
		})
}

func newK9sCommand() *cobra.Command {
	return newEmbeddedToolCommand("monitor", lang.CmdToolsMonitorShort, []string{"m", "k9s"},
		func(_ []string, _ genericiooptions.IOStreams) (*cobra.Command, error) {
			return k9s.NewCommand()
		})
}

func newKubectlCommand() *cobra.Command {
	return newEmbeddedToolCommand("kubectl", "kubectl controls the Kubernetes cluster manager", []string{"k"},
		func(args []string, streams genericiooptions.IOStreams) (*cobra.Command, error) {
			return kubectl.NewCommand(args, streams), nil
		})
}

func newSbomCommand() *cobra.Command {
	return newEmbeddedToolCommand("sbom", lang.CmdToolsSbomShort, []string{"s", "syft"},
		func(_ []string, _ genericiooptions.IOStreams) (*cobra.Command, error) {
			return syft.NewCommand(), nil
		})
}

func newYQCommand() *cobra.Command {
	return newEmbeddedToolCommand("yq", "yq is a lightweight and portable command-line data file processor.", nil,
		func(_ []string, _ genericiooptions.IOStreams) (*cobra.Command, error) {
			return yq.NewCommand(), nil
		})
}

func newEmbeddedToolCommand(name, short string, aliases []string, newRoot func([]string, genericiooptions.IOStreams) (*cobra.Command, error)) *cobra.Command {
	return &cobra.Command{
		Use:         name,
		Short:       short,
		Aliases:     aliases,
		Annotations: map[string]string{embeddedToolRoute: "true"},
		// The wrapper passes the tool's arguments to its native parser.
		DisableFlagParsing: true,
		PersistentPreRun:   warnEmbeddedToolFlags,
		RunE: func(route *cobra.Command, args []string) error {
			embeddedToolMu.Lock()
			defer embeddedToolMu.Unlock()

			streams := genericiooptions.IOStreams{In: route.InOrStdin(), Out: route.OutOrStdout(), ErrOut: route.ErrOrStderr()}
			// Keep the native root detached. Plugin lookup and tool introspection
			// then see only the tool's own commands and flags.
			root, err := newRoot(args, streams)
			if err != nil {
				return err
			}
			if root.Annotations == nil {
				root.Annotations = make(map[string]string)
			}
			root.Annotations[cobra.CommandDisplayNameAnnotation] = route.CommandPath()
			ReplaceCommandName(root.Name(), route.CommandPath(), root)

			root.SetIn(streams.In)
			root.SetOut(streams.Out)
			root.SetErr(streams.ErrOut)
			setEmbeddedFlagOutput(root, streams.ErrOut)

			// An empty argument list must not make Cobra fall back to os.Args.
			root.SetArgs(append([]string{}, args...))
			root.SilenceUsage = true
			root.SilenceErrors = true
			return root.ExecuteContext(route.Context())
		},
	}
}

// Send pflag diagnostics directly to stderr. Cobra otherwise buffers them and
// writes them through the command output stream, which may carry JSON or YAML.
func setEmbeddedFlagOutput(cmd *cobra.Command, stderr io.Writer) {
	cmd.Flags().SetOutput(stderr)
	for _, child := range cmd.Commands() {
		setEmbeddedFlagOutput(child, stderr)
	}
}

func warnEmbeddedToolFlags(route *cobra.Command, _ []string) {
	var ignored []string
	route.Root().PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.Changed {
			ignored = append(ignored, "--"+flag.Name)
		}
	})
	if len(ignored) > 0 {
		route.PrintErrf("Warning: Zarf global flags are deprecated and ignored for embedded tools. Remove these flags: %s\n", strings.Join(ignored, ", "))
	}
}

// findEmbeddedTool keeps the native argument suffix intact, dropping any
// Zarf globals before the tools group from the tool's arguments.
func findEmbeddedTool(root *cobra.Command, args []string) (tool *cobra.Command, nativeArgs []string, prefixEnd int) {
	tool, nativeArgs, err := root.Find(args)
	if err != nil || tool.Annotations[embeddedToolRoute] != "true" {
		return nil, nil, 0
	}
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") {
		return tool, nativeArgs, 0
	}
	group := tool.Parent()
	for i, arg := range args {
		if arg != group.Name() && !group.HasAlias(arg) {
			continue
		}
		// A flag value may have the same spelling as the group.
		if found, _, err := root.Find(args[:i+1]); err == nil && found == group {
			_, nativeArgs, err := root.Find(args[i:])
			if err == nil {
				return tool, nativeArgs, i
			}
		}
	}
	return nil, nil, 0
}

func parseEmbeddedToolPrefix(root *cobra.Command, args []string) error {
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") {
		return nil
	}
	_, _, prefixEnd := findEmbeddedTool(root, args)
	if prefixEnd == 0 {
		return nil
	}
	if err := root.ParseFlags(args[:prefixEnd]); err != nil {
		return err
	}
	root.SetArgs(args[prefixEnd:])
	return nil
}
