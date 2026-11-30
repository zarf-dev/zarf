// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/zarf-dev/zarf/src/types"
)

func addSourceRegistryTLSFlags(cmd *cobra.Command, v *viper.Viper, opts *types.RegistryTLSOptions) {
	fs := cmd.Flags()
	fs.StringVar(&opts.CAFile, "source-tls-ca", v.GetString(VPkgSourceTLSCA),
		"Path to a PEM-encoded CA bundle for the source Zarf package registry")
	fs.StringVar(&opts.CertFile, "source-tls-cert", v.GetString(VPkgSourceTLSCert),
		"Path to a PEM-encoded client certificate chain for the source Zarf package registry")
	fs.StringVar(&opts.KeyFile, "source-tls-key", v.GetString(VPkgSourceTLSKey),
		"Path to a PEM-encoded client private key for the source Zarf package registry")
	cmd.MarkFlagsRequiredTogether("source-tls-cert", "source-tls-key")
}

func addDestinationRegistryTLSFlags(cmd *cobra.Command, v *viper.Viper, opts *types.RegistryTLSOptions) {
	fs := cmd.Flags()
	fs.StringVar(&opts.CAFile, "destination-tls-ca", v.GetString(VPkgDestinationTLSCA),
		"Path to a PEM-encoded CA bundle for the destination Zarf package registry")
	fs.StringVar(&opts.CertFile, "destination-tls-cert", v.GetString(VPkgDestinationTLSCert),
		"Path to a PEM-encoded client certificate chain for the destination Zarf package registry")
	fs.StringVar(&opts.KeyFile, "destination-tls-key", v.GetString(VPkgDestinationTLSKey),
		"Path to a PEM-encoded client private key for the destination Zarf package registry")
	cmd.MarkFlagsRequiredTogether("destination-tls-cert", "destination-tls-key")
}
