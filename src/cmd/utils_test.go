// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestReplaceCommandName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		from     string
		to       string
		example  string
		expected string
	}{
		{
			name:     "preserves filenames formats and descriptions",
			from:     "syft",
			to:       "zarf tools sbom",
			example:  "  syft convert img.syft.json -o syft-json=out.syft.json    convert a syft SBOM",
			expected: "  zarf tools sbom convert img.syft.json -o syft-json=out.syft.json    convert a syft SBOM",
		},
		{
			name:     "environment-prefixed command",
			from:     "syft",
			to:       "zarf tools sbom",
			example:  "  SYFT_CONVERT_PASSTHROUGH_EXACT_FORMAT=true syft convert img.syft.json -o syft-json=out.syft.json",
			expected: "  SYFT_CONVERT_PASSTHROUGH_EXACT_FORMAT=true zarf tools sbom convert img.syft.json -o syft-json=out.syft.json",
		},
		{
			name:     "quoted environment values and shell prompt",
			from:     "kubectl",
			to:       "zarf tools kubectl",
			example:  "\t$ KUBE_EDITOR='code --wait' CONTEXT=dev kubectl edit service/kubectl",
			expected: "\t$ KUBE_EDITOR='code --wait' CONTEXT=dev zarf tools kubectl edit service/kubectl",
		},
		{
			name:     "pipeline command",
			from:     "helm",
			to:       "zarf tools helm",
			example:  "    echo \"$GITHUB_TOKEN\" | helm registry login ghcr.io -u $GITHUB_USER --password-stdin",
			expected: "    echo \"$GITHUB_TOKEN\" | zarf tools helm registry login ghcr.io -u $GITHUB_USER --password-stdin",
		},
		{
			name:     "multiple commands in a pipeline",
			from:     "kubectl",
			to:       "zarf tools kubectl",
			example:  "kubectl create service clusterip my-svc --dry-run=client -o yaml | kubectl set selector --local -f - 'environment=qa' -o yaml | kubectl create -f -",
			expected: "zarf tools kubectl create service clusterip my-svc --dry-run=client -o yaml | zarf tools kubectl set selector --local -f - 'environment=qa' -o yaml | zarf tools kubectl create -f -",
		},
		{
			name:     "does not replace other executable names or prose",
			from:     "syft",
			to:       "zarf tools sbom",
			example:  "syft-json --help\n  echo syft\n# Run syft to generate an SBOM\nConvert a syft SBOM.",
			expected: "syft-json --help\n  echo syft\n# Run syft to generate an SBOM\nConvert a syft SBOM.",
		},
		{
			name:     "bare command",
			from:     "helm",
			to:       "zarf tools helm",
			example:  "helm",
			expected: "zarf tools helm",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			command := &cobra.Command{Example: tt.example}
			ReplaceCommandName(tt.from, tt.to, command)
			require.Equal(t, tt.expected, command.Example)
		})
	}
}
