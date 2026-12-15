// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cmd contains the CLI commands for Zarf.
package cmd

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// ReplaceCommandName replaces executable names in examples throughout the command tree.
func ReplaceCommandName(from, to string, c *cobra.Command) *cobra.Command {
	// Commands can follow indentation, a shell prompt, a pipeline, or environment assignments.
	prefix := `(?m)((?:^[ \t]*(?:\$[ \t]+)?|[|;&][ \t]*)(?:[A-Za-z_][A-Za-z0-9_]*=(?:'[^'\r\n]*'|"[^"\r\n]*"|[^ \t\r\n]+)[ \t]+)*)`
	pattern := regexp.MustCompile(prefix + regexp.QuoteMeta(from) + `([ \t]|$)`)
	replacement := "${1}" + strings.ReplaceAll(to, "$", "$$") + "${2}"
	replaceCommandExamples(c, pattern, replacement)
	return c
}

func replaceCommandExamples(c *cobra.Command, pattern *regexp.Regexp, replacement string) {
	c.Example = pattern.ReplaceAllString(c.Example, replacement)
	for _, sub := range c.Commands() {
		replaceCommandExamples(sub, pattern, replacement)
	}
}
