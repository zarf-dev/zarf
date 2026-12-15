// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package utils provides generic helper functions.
package utils

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestReadYaml_KubernetesTypeMeta(t *testing.T) {
	t.Parallel()

	manifestPath := filepath.Join(t.TempDir(), "configmap.yaml")
	manifest := []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: example\n")
	require.NoError(t, os.WriteFile(manifestPath, manifest, 0o600))

	var configMap corev1.ConfigMap
	require.NoError(t, ReadYaml(manifestPath, &configMap))
	require.Equal(t, "ConfigMap", configMap.Kind)
	require.Equal(t, "v1", configMap.APIVersion)
}

func TestReloadYamlTemplate_ReplacementEscaping(t *testing.T) {
	t.Parallel()

	type config struct {
		Value     string            `yaml:"value"`
		Embedded  string            `yaml:"embedded"`
		Multiline string            `yaml:"multiline"`
		Map       map[string]string `yaml:"map"`
	}

	tests := []struct {
		name  string
		value string
	}{
		{name: "windows path", value: `C:\Users\zarf\package`},
		{name: "regex", value: `^foo\.(bar|baz)$`},
		{name: "newline", value: "line one\nline two"},
		{name: "quotes", value: `a "quoted" value`},
		{name: "json", value: `{"key":"value"}`},
		{name: "trailing backslash", value: `trailing\`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := config{
				Value:     "###ZARF_VAR_VALUE###",
				Embedded:  "prefix-###ZARF_VAR_VALUE###-suffix",
				Multiline: "first line\n###ZARF_VAR_VALUE###\nlast line",
				Map:       map[string]string{"###ZARF_VAR_VALUE###": "###ZARF_VAR_VALUE###"},
			}
			require.NoError(t, ReloadYamlTemplate(&cfg, map[string]string{"###ZARF_VAR_VALUE###": tt.value}))
			require.Equal(t, tt.value, cfg.Value)
			require.Equal(t, "prefix-"+tt.value+"-suffix", cfg.Embedded)
			require.Equal(t, "first line\n"+tt.value+"\nlast line", cfg.Multiline)
			require.Equal(t, tt.value, cfg.Map[tt.value])
		})
	}
}

func TestReloadYamlTemplate_DoesNotReexpandReplacement(t *testing.T) {
	t.Parallel()

	cfg := struct {
		First  string `yaml:"first"`
		Second string `yaml:"second"`
	}{
		First:  "###ZARF_VAR_FIRST###",
		Second: "###ZARF_VAR_SECOND###",
	}
	require.NoError(t, ReloadYamlTemplate(&cfg, map[string]string{
		"###ZARF_VAR_FIRST###":  "###ZARF_VAR_SECOND###",
		"###ZARF_VAR_SECOND###": "second",
	}))
	require.Equal(t, "###ZARF_VAR_SECOND###", cfg.First)
	require.Equal(t, "second", cfg.Second)
}
