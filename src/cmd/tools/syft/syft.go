// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package syft constructs the embedded Syft command tree.
package syft

import (
	"runtime/debug"

	"github.com/anchore/clio"
	syftCLI "github.com/anchore/syft/cmd/syft/cli"
	"github.com/spf13/cobra"

	"github.com/zarf-dev/zarf/src/cmd/internal/buildversion"
)

// NewCommand returns a Syft root.
func NewCommand() *cobra.Command {
	info, _ := debug.ReadBuildInfo()
	return syftCLI.Command(identification(info))
}

func identification(info *debug.BuildInfo) clio.Identification {
	return clio.Identification{
		Name:    "syft",
		Version: buildversion.FromInfo(info, "github.com/anchore/syft"),
	}
}
