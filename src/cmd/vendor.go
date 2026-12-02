// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cmd contains the CLI commands for Zarf.
package cmd

import (
	"os"
	"strings"

	"slices"

	"github.com/spf13/cobra"
	"github.com/zarf-dev/zarf/src/config"
)

var vendorCmds = append([]string{"kubectl", "k", "syft", "sbom", "s"}, legacyVendorCmds...)

var legacyVendorCmds = []string{
	"k9s",
	"monitor",
	"m",
	"registry",
	"r",
	"helm",
	"h",
	"yq",
}

// checkVendorOnlyFromArgs checks if the command being run is a vendor-only command
func checkVendorOnlyFromArgs() bool {
	// Check for "zarf tools|t <cmd>" where <cmd> is in the vendorCmd list
	return IsVendorCmd(os.Args, vendorCmds)
}

// checkVendorOnlyFromPath checks if the cobra command is a vendor-only command
func checkVendorOnlyFromPath(cmd *cobra.Command) bool {
	args := strings.Split(cmd.CommandPath(), " ")
	// Check for "zarf tools|t <cmd>" where <cmd> is in the vendorCmd list
	return IsVendorCmd(args, vendorCmds)
}

// legacyVendorCmdInArgs reports whether the invocation targets an attached vendored tool, allowing for root
// flags before the subcommand as in `zarf --log-level info tools helm list`. Unlike
// IsVendorCmd that form still needs the root flags registered, so this is only used to avoid
// colliding with the flags the vendored command defines for itself.
// shortcut: a literal "tools" argument elsewhere (say a directory named tools) also matches,
// costing only the -l/-a shorthands; upgrade to real flag parsing if that ever bites.
func legacyVendorCmdInArgs(args []string) bool {
	for i, arg := range args {
		if arg == "tools" || arg == "t" {
			return i+1 < len(args) && slices.Contains(legacyVendorCmds, args[i+1])
		}
	}
	return false
}

// IsVendorCmd checks if the command is a vendor command.
func IsVendorCmd(args []string, vendoredCmds []string) bool {
	if config.ActionsCommandZarfPrefix != "" {
		args = args[1:]
	}

	// under the hood cobra uses the subcommand "__complete" to populate the various shell commands/arguments
	// because of that we remove the argument containing the "__complete", then proceed our normal logic.
	if len(args) > 1 {
		if args[1] == cobra.ShellCompRequestCmd || args[1] == cobra.ShellCompNoDescRequestCmd {
			args = args[1:]
		}
	}

	if len(args) > 2 {
		if args[1] == "tools" || args[1] == "t" {
			if slices.Contains(vendoredCmds, args[2]) {
				return true
			}
		}
	}

	return false
}
