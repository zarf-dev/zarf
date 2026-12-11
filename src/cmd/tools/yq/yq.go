// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package yq constructs the embedded yq command tree.
package yq

import (
	yqcmd "github.com/mikefarah/yq/v4/cmd"
	"github.com/spf13/cobra"
)

// NewCommand returns a yq root.
func NewCommand() *cobra.Command {
	root := yqcmd.New()
	// yq runs an expression directly when there is no explicit subcommand.
	root.Args = cobra.ArbitraryArgs
	return root
}
