// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"errors"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/zarf-dev/zarf/src/types"
)

func registryRemoteOptions(tlsOptions types.RegistryTLSOptions) types.RemoteOptions {
	opts := defaultRemoteOptions()
	opts.RegistryTLS = tlsOptions
	return opts
}

func newSourceRegistryTLSFlagSet(v *viper.Viper, opts *types.RegistryTLSOptions) *pflag.FlagSet {
	fs := pflag.NewFlagSet("source-tls", pflag.ContinueOnError)
	fs.StringVar(&opts.CAFile, "source-tls-ca", v.GetString(VPkgSourceTLSCA),
		"Path to a PEM-encoded CA bundle used to verify source Zarf package registries (adds to system trust)")
	fs.StringVar(&opts.CertFile, "source-tls-cert", v.GetString(VPkgSourceTLSCert),
		"Path to a PEM-encoded client certificate chain used to authenticate to source Zarf package registries")
	fs.StringVar(&opts.KeyFile, "source-tls-key", v.GetString(VPkgSourceTLSKey),
		"Path to the PEM-encoded private key for the source Zarf package registry client certificate")
	return fs
}

func newDestinationRegistryTLSFlagSet(v *viper.Viper, opts *types.RegistryTLSOptions) *pflag.FlagSet {
	fs := pflag.NewFlagSet("destination-tls", pflag.ContinueOnError)
	fs.StringVar(&opts.CAFile, "destination-tls-ca", v.GetString(VPkgDestinationTLSCA),
		"Path to a PEM-encoded CA bundle used to verify destination Zarf package registries (adds to system trust)")
	fs.StringVar(&opts.CertFile, "destination-tls-cert", v.GetString(VPkgDestinationTLSCert),
		"Path to a PEM-encoded client certificate chain used to authenticate to destination Zarf package registries")
	fs.StringVar(&opts.KeyFile, "destination-tls-key", v.GetString(VPkgDestinationTLSKey),
		"Path to the PEM-encoded private key for the destination Zarf package registry client certificate")
	return fs
}

// registryTLSPreRunE checks resolved values so either member of the pair can
// come from a flag, a config file, or the environment.
func registryTLSPreRunE(source, destination *types.RegistryTLSOptions, preRunE func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if incompleteRegistryTLSKeyPair(destination) {
			return errors.New("--destination-tls-cert and --destination-tls-key must be provided together")
		}
		if incompleteRegistryTLSKeyPair(source) {
			return errors.New("--source-tls-cert and --source-tls-key must be provided together")
		}
		if preRunE != nil {
			return preRunE(cmd, args)
		}
		return nil
	}
}

func incompleteRegistryTLSKeyPair(opts *types.RegistryTLSOptions) bool {
	return opts != nil && (opts.CertFile == "") != (opts.KeyFile == "")
}
