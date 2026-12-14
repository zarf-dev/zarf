// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/zarf-dev/zarf/src/config/lang"
	"github.com/zarf-dev/zarf/src/internal/format"
)

// FIXME: not sure it deserves it's own file
func addOCIChunkSizeFlag(cmd *cobra.Command, v *viper.Viper, size *int64) {
	const flag = "oci-chunk-size"
	var value string
	cmd.Flags().StringVar(&value, flag, v.GetString(VPkgOCIChunkSize), lang.CmdPackageFlagOCIChunkSize)

	preRun := cmd.PreRunE
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		bytes, err := format.ParseBytes(value)
		if err != nil {
			return fmt.Errorf("invalid --%s %q: %w", flag, value, err)
		}
		*size = bytes
		if preRun != nil {
			return preRun(cmd, args)
		}
		return nil
	}
}
