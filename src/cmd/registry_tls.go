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

const registryTLSFlagGroupTitle = "Package Registry TLS Flags"

func registryRemoteOptions(tlsOptions types.RegistryTLSOptions) types.RemoteOptions {
	opts := defaultRemoteOptions()
	opts.RegistryTLS = tlsOptions
	return opts
}

func newSourceRegistryTLSFlagSet(v *viper.Viper, opts *types.RegistryTLSOptions, configPrefix string) *pflag.FlagSet {
	fs := pflag.NewFlagSet("source-registry-tls", pflag.ContinueOnError)
	key := configPrefix + ".source_registry.tls_"
	fs.StringVar(&opts.CAFile, "source-registry-tls-ca", v.GetString(key+"ca"),
		"Path to a PEM-encoded CA bundle used to verify source Zarf package registries (adds to system trust)")
	fs.StringVar(&opts.CertFile, "source-registry-tls-cert", v.GetString(key+"cert"),
		"Path to a PEM-encoded client certificate chain used to authenticate to source Zarf package registries")
	fs.StringVar(&opts.KeyFile, "source-registry-tls-key", v.GetString(key+"key"),
		"Path to the PEM-encoded private key for the source Zarf package registry client certificate")
	annotateFlagGroup(fs, registryTLSFlagGroupTitle)
	return fs
}

func newDestinationRegistryTLSFlagSet(v *viper.Viper, opts *types.RegistryTLSOptions, configPrefix string) *pflag.FlagSet {
	fs := pflag.NewFlagSet("destination-registry-tls", pflag.ContinueOnError)
	key := configPrefix + ".destination_registry.tls_"
	fs.StringVar(&opts.CAFile, "destination-registry-tls-ca", v.GetString(key+"ca"),
		"Path to a PEM-encoded CA bundle used to verify destination Zarf package registries (adds to system trust)")
	fs.StringVar(&opts.CertFile, "destination-registry-tls-cert", v.GetString(key+"cert"),
		"Path to a PEM-encoded client certificate chain used to authenticate to destination Zarf package registries")
	fs.StringVar(&opts.KeyFile, "destination-registry-tls-key", v.GetString(key+"key"),
		"Path to the PEM-encoded private key for the destination Zarf package registry client certificate")
	annotateFlagGroup(fs, registryTLSFlagGroupTitle)
	return fs
}

// registryTLSPreRunE checks resolved values so either member of the pair can
// come from a flag, a config file, or the environment.
func registryTLSPreRunE(source, destination *types.RegistryTLSOptions, preRunE func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if incompleteRegistryTLSKeyPair(destination) {
			return errors.New("--destination-registry-tls-cert and --destination-registry-tls-key must be provided together")
		}
		if incompleteRegistryTLSKeyPair(source) {
			return errors.New("--source-registry-tls-cert and --source-registry-tls-key must be provided together")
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
