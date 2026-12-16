// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package k9s exposes the embedded K9s command tree.
package k9s

import (
	"flag"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/klog/v2"

	_ "unsafe" // required by go:linkname

	_ "github.com/derailed/k9s/cmd" // initialize the upstream command
)

//go:linkname root github.com/derailed/k9s/cmd.rootCmd
var root *cobra.Command

// NewCommand prepares the upstream K9s root for execution.
// K9s owns a process-wide command. Callers must serialize construction and execution.
func NewCommand() (*cobra.Command, error) {
	for _, child := range root.Commands() {
		if child.Name() == cobra.ShellCompRequestCmd {
			root.RemoveCommand(child)
		}
	}
	if err := resetFlags(root); err != nil {
		return nil, err
	}

	// Match the K9s executable's klog setup without registering flags on the host.
	logFlags := flag.NewFlagSet("k9s", flag.ContinueOnError)
	klog.InitFlags(logFlags)
	for name, value := range map[string]string{
		"logtostderr": "false", "alsologtostderr": "false", "stderrthreshold": "fatal", "v": "0",
	} {
		if err := logFlags.Set(name, value); err != nil {
			return nil, err
		}
	}
	return root, nil
}

// resetFlags restores flag defaults throughout K9s's shared command tree before each invocation.
// This is because K9s uses a shared command tree and flags are global, so we need to reset them to their defaults before each invocation to avoid conflicts.
func resetFlags(cmd *cobra.Command) error {
	var resetErr error
	reset := func(f *pflag.Flag) {
		if !f.Changed || resetErr != nil {
			return
		}
		if value, ok := f.Value.(pflag.SliceValue); ok && f.DefValue == "[]" {
			resetErr = value.Replace(nil)
		} else {
			resetErr = f.Value.Set(f.DefValue)
		}
		if resetErr != nil {
			resetErr = fmt.Errorf("resetting K9s flag %s: %w", f.Name, resetErr)
		}
		f.Changed = false
	}
	cmd.Flags().VisitAll(reset)
	cmd.PersistentFlags().VisitAll(reset)
	if resetErr != nil {
		return resetErr
	}
	for _, child := range cmd.Commands() {
		if err := resetFlags(child); err != nil {
			return err
		}
	}
	return nil
}
