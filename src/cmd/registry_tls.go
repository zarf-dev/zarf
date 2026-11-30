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
		"Path to a PEM-encoded CA bundle used to verify source Zarf package registries (adds to system trust)")
	fs.StringVar(&opts.CertFile, "source-tls-cert", v.GetString(VPkgSourceTLSCert),
		"Path to a PEM-encoded client certificate chain used to authenticate to source Zarf package registries")
	fs.StringVar(&opts.KeyFile, "source-tls-key", v.GetString(VPkgSourceTLSKey),
		"Path to the PEM-encoded private key for the source Zarf package registry client certificate")
	cmd.MarkFlagsRequiredTogether("source-tls-cert", "source-tls-key")
}

func addDestinationRegistryTLSFlags(cmd *cobra.Command, v *viper.Viper, opts *types.RegistryTLSOptions) {
	fs := cmd.Flags()
	fs.StringVar(&opts.CAFile, "destination-tls-ca", v.GetString(VPkgDestinationTLSCA),
		"Path to a PEM-encoded CA bundle used to verify destination Zarf package registries (adds to system trust)")
	fs.StringVar(&opts.CertFile, "destination-tls-cert", v.GetString(VPkgDestinationTLSCert),
		"Path to a PEM-encoded client certificate chain used to authenticate to destination Zarf package registries")
	fs.StringVar(&opts.KeyFile, "destination-tls-key", v.GetString(VPkgDestinationTLSKey),
		"Path to the PEM-encoded private key for the destination Zarf package registry client certificate")
	cmd.MarkFlagsRequiredTogether("destination-tls-cert", "destination-tls-key")
}
