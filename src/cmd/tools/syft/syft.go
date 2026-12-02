// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package syft constructs the embedded Syft command tree.
package syft

import (
	"github.com/anchore/clio"
	syftCLI "github.com/anchore/syft/cmd/syft/cli"
	"github.com/spf13/cobra"
)

// NewCommand returns a Syft root that reports the supplied build version.
func NewCommand(buildVersion string) *cobra.Command {
	return syftCLI.Command(clio.Identification{
		Name:    "syft",
		Version: buildVersion,
	})
}
