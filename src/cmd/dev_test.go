// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cmd contains the CLI commands for Zarf.
package cmd

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/feature"
	"github.com/zarf-dev/zarf/src/pkg/utils"
)

func TestParseValuesCoercesSetValues(t *testing.T) {
	t.Parallel()
	vals, err := parseValues(context.Background(), nil, map[string]string{
		"myBooleanVar":   "true",
		"app.replicas":   "3",
		"site.name":      "my-site",
		"app.version":    "1.0.0",
		"nested.enabled": "false",
	})
	require.NoError(t, err)
	app, ok := vals["app"].(map[string]any)
	require.True(t, ok)
	site, ok := vals["site"].(map[string]any)
	require.True(t, ok)
	nested, ok := vals["nested"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, vals["myBooleanVar"])
	require.Equal(t, int64(3), app["replicas"])
	require.Equal(t, "my-site", site["name"])
	require.Equal(t, "1.0.0", app["version"])
	require.Equal(t, false, nested["enabled"])
}

func TestParseValuesMergesConfigBaseWithCLI(t *testing.T) {
	t.Parallel()
	v := viper.New()
	v.Set(VPkgRemoveSetValues, map[string]string{"app.name": "fromConfig", "app.replicas": "1"})

	// Mirror the merge every set-values command performs: config set_values are the base,
	// CLI --set-values are applied after so they win per-key.
	cliSetValues := map[string]string{"app.replicas": "5", "app.tag": "latest"}
	setValues := mergeMap(v.GetStringMapString(VPkgRemoveSetValues), cliSetValues)

	vals, err := parseValues(context.Background(), nil, setValues)
	require.NoError(t, err)
	app, ok := vals["app"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "fromConfig", app["name"], "config-only key must survive when CLI values are provided")
	require.Equal(t, int64(5), app["replicas"], "CLI value must override config base per key")
	require.Equal(t, "latest", app["tag"], "CLI-only key must be applied")
}

func TestDevInspectManifests(t *testing.T) {
	t.Parallel()

	// Enable values feature for tests (ignore error if already set by a sibling test)
	_ = feature.Set([]feature.Feature{{Name: feature.Values, Enabled: true}}) //nolint:errcheck

	tests := []struct {
		name               string
		definitionDir      string
		expectedOutput     string
		packageName        string
		deploySetVariables map[string]string
		createSetPkgTmpl   map[string]string
		valuesFiles        []string
		setValues          map[string]string
		kubeVersion        string
		flavor             string
		expectedErr        string
	}{
		{
			name:           "manifest inspect",
			packageName:    "manifests",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest", "expected.yaml"),
			deploySetVariables: map[string]string{
				"REPLICAS": "2",
			},
		},
		{
			name:           "kustomize inspect",
			packageName:    "kustomize",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "kustomize"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "kustomize", "expected.yaml"),
		},
		{
			name:           "chart inspect",
			packageName:    "chart",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "chart"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "chart", "expected.yaml"),
			kubeVersion:    "1.25",
			deploySetVariables: map[string]string{
				"REPLICAS": "2",
				"PORT":     "8080",
				"LABEL":    "httpd",
			},
		},
		{
			name:           "variable templates inspect",
			packageName:    "variable-templates",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "variable-templates"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "variable-templates", "expected.yaml"),
			createSetPkgTmpl: map[string]string{
				"HTTPD_VERSION": "1.0.0",
				"LABEL":         "httpd",
			},
			deploySetVariables: map[string]string{
				"REPLICAS": "2",
			},
			flavor: "cool",
		},
		{
			name:          "empty inspect",
			packageName:   "empty",
			definitionDir: filepath.Join("testdata", "inspect-manifests", "empty"),
			expectedErr:   "0 manifests found",
		},
		{
			name:           "manifest with CLI values only",
			packageName:    "manifest-with-values",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest-with-values"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest-with-values", "expected.yaml"),
			valuesFiles: []string{
				filepath.Join("testdata", "inspect-manifests", "manifest-with-values", "user-values.yaml"),
			},
			setValues: map[string]string{
				"replicas": "5",
				"imageTag": "latest",
			},
		},
		{
			name:           "manifest with package default values",
			packageName:    "manifest-with-package-values",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest-with-package-values"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest-with-package-values", "expected-default.yaml"),
		},
		{
			name:           "manifest with package values overridden by CLI",
			packageName:    "manifest-with-package-values",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest-with-package-values"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest-with-package-values", "expected-override.yaml"),
			setValues: map[string]string{
				"app.name":             "overridden-app",
				"app.replicas":         "5",
				"app.image.repository": "nginx",
				"app.image.tag":        "latest",
				"app.port":             "8080",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Inspect manifests
			buf := new(bytes.Buffer)
			opts := devInspectManifestsOptions{
				outputWriter:       buf,
				kubeVersion:        tc.kubeVersion,
				deploySetVariables: tc.deploySetVariables,
				createSetPkgTmpl:   tc.createSetPkgTmpl,
				valuesFiles:        tc.valuesFiles,
				setValues:          tc.setValues,
				flavor:             tc.flavor,
			}
			err := opts.run(context.Background(), []string{tc.definitionDir})
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)

			// validate
			expected, err := os.ReadFile(tc.expectedOutput)
			require.NoError(t, err)
			// Since we have multiple yamls split by the --- syntax we have to split them to accurately test
			expectedYAMLs, err := utils.SplitYAMLToString(expected)
			require.NoError(t, err)
			actualYAMLs, err := utils.SplitYAMLToString(buf.Bytes())
			require.NoError(t, err)
			require.Equal(t, expectedYAMLs, actualYAMLs)
		})
	}
}

func TestDevInspectValuesFiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		definitionDir  string
		expectedOutput string
		packageName    string
		setVariables   map[string]string
		valuesFiles    []string
		setValues      map[string]string
		expectedErr    string
		components     string
	}{
		{
			name:           "chart inspect",
			packageName:    "chart",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart", "expected.yaml"),
			setVariables: map[string]string{
				"REPLICAS":    "2",
				"DESCRIPTION": ".chart.variables takes priority",
				"PORT":        "8080",
			},
		},
		{
			name:           "chart inspect with one component",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart", "expected-httpd-component.yaml"),
			components:     "httpd-local",
			setVariables: map[string]string{
				"REPLICAS":    "2",
				"DESCRIPTION": ".chart.variables takes priority",
				"PORT":        "8080",
			},
		},
		{
			name:          "unknown component",
			definitionDir: filepath.Join("testdata", "inspect-values-files", "chart"),
			components:    "does-not-exist",
			expectedErr:   "no components matched",
		},
		{
			name:          "manifest inspect -> fail with no values-files",
			packageName:   "manifests",
			definitionDir: filepath.Join("testdata", "inspect-manifests", "manifest"),
			expectedErr:   "0 values files found",
		},
		{
			name:           "chart with values from file and CLI",
			packageName:    "chart-with-values",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart-with-values"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart-with-values", "expected.yaml"),
			setVariables: map[string]string{
				"REPLICAS": "3",
			},
			valuesFiles: []string{
				filepath.Join("testdata", "inspect-values-files", "chart-with-values", "user-values.yaml"),
			},
			setValues: map[string]string{
				"customField": "fromCLI",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Inspect manifests
			buf := new(bytes.Buffer)
			opts := devInspectValuesFilesOptions{
				outputWriter:       buf,
				deploySetVariables: tc.setVariables,
				valuesFiles:        tc.valuesFiles,
				setValues:          tc.setValues,
				components:         tc.components,
			}
			err := opts.run(context.Background(), []string{tc.definitionDir})
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)

			// validate
			expected, err := os.ReadFile(tc.expectedOutput)
			require.NoError(t, err)
			// Since we have multiple yamls split by the --- syntax we have to split them to accurately test
			expectedYAMLs, err := utils.SplitYAMLToString(expected)
			require.NoError(t, err)
			actualYAMLs, err := utils.SplitYAMLToString(buf.Bytes())
			require.NoError(t, err)
			require.Equal(t, expectedYAMLs, actualYAMLs)
		})
	}
}

func TestDevSha256Sum(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		sourceURL   string
		extractPath string
		sha256sum   string
		expectedErr string
	}{
		{
			name:      "dev sha of tar ball",
			sourceURL: filepath.Join("..", "pkg", "packager", "assemble", "testdata", "zarf-package", "archive.tar"),
			sha256sum: "69b50ad92da0d32398fe1e5950ab28991c2220603daa2bce1a470e9afde95687",
		},
		{
			name:        "dev sha of tar ball with extract path",
			sourceURL:   filepath.Join("..", "pkg", "packager", "assemble", "testdata", "zarf-package", "archive.tar"),
			sha256sum:   "84ff92691f909a05b224e1c56abb4864f01b4f8e3c854e4bb4c7baf1d3f6d652",
			extractPath: "archive-data.txt",
		},
		{
			name:        "dev sha file does not exist",
			sourceURL:   filepath.Join("..", "pkg", "packager", "assemble", "testdata", "zarf-package", "archive.tar.zstd"),
			expectedErr: "unable to compute the SHA256SUM hash",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := devSha256SumOptions{
				extractPath: tc.extractPath,
			}
			out, err := opts.compute(context.Background(), tc.sourceURL)
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.sha256sum, out)
		})
	}
}

// TestDevSha256SumRemoteExtractPathDoesNotCollideWithDownload is a
// regression test: the download tmp dir and the extract-path tmp dir used to
// be the same directory, so a remote source whose basename matched
// extract-path would have the downloaded archive overwritten by its own
// extracted content mid-read. The archive entry here is named the same as
// the URL it's served from, reproducing that exact collision; it must now
// succeed since the two tmp dirs are separate. The archive is built at test
// time (not committed) to keep no binary fixtures in the repo.
func TestDevSha256SumRemoteExtractPathDoesNotCollideWithDownload(t *testing.T) {
	t.Parallel()

	const (
		entryName = "same.tar"
		payload   = "regression test payload"
	)

	archivePath := filepath.Join(t.TempDir(), "outer.tar")
	outer, err := os.Create(archivePath)
	require.NoError(t, err)
	tw := tar.NewWriter(outer)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: entryName, Size: int64(len(payload)), Mode: 0o644}))
	_, err = tw.Write([]byte(payload))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, outer.Close())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, archivePath)
	}))
	t.Cleanup(srv.Close)

	opts := devSha256SumOptions{extractPath: entryName}
	out, err := opts.compute(context.Background(), srv.URL+"/"+entryName)
	require.NoError(t, err)

	sum := sha256.Sum256([]byte(payload))
	require.Equal(t, hex.EncodeToString(sum[:]), out)
}

func TestDevInspectManifests_ChartIntegerTypes(t *testing.T) {
	t.Parallel()

	_ = feature.Set([]feature.Feature{{Name: feature.Values, Enabled: true}}) //nolint:errcheck

	dir := t.TempDir()
	chartDir := filepath.Join(dir, "chart", "templates")
	require.NoError(t, os.MkdirAll(chartDir, 0o755))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "chart", "Chart.yaml"), []byte("apiVersion: v2\nname: repro\nversion: 0.1.0\n"), 0o600))
	cmTemplate := `apiVersion: v1
kind: ConfigMap
metadata:
  name: repro
data:
  replicas: {{ .Values.replicas | quote }}
  kind: {{ kindOf .Values.replicas | quote }}
  resolved: {{ ternary (.Values.replicas | toString) "3 (fallback)" (or (kindIs "int64" .Values.replicas) (kindIs "float64" .Values.replicas)) | quote }}
`
	require.NoError(t, os.WriteFile(filepath.Join(chartDir, "cm.yaml"), []byte(cmTemplate), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package-values.yaml"), []byte("app:\n  replicas: 2\n"), 0o600))

	deployValuesFile := filepath.Join(dir, "deploy-values.yaml")
	require.NoError(t, os.WriteFile(deployValuesFile, []byte("app:\n  replicas: 2\n"), 0o600))

	zarfYAML := `kind: ZarfPackageConfig
metadata:
  name: repro
  version: 0.0.1
values:
  files:
    - package-values.yaml
components:
  - name: app
    required: true
    charts:
      - name: repro
        namespace: repro
        localPath: chart
        version: 0.1.0
        values:
          - sourcePath: ".app"
            targetPath: "."
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(zarfYAML), 0o600))

	tests := []struct {
		name        string
		valuesFiles []string
		setValues   map[string]string
	}{
		{name: "package values file"},
		{name: "deploy-time values file", valuesFiles: []string{deployValuesFile}},
		{name: "set-values flag", setValues: map[string]string{"app.replicas": "2"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := new(bytes.Buffer)
			opts := devInspectManifestsOptions{
				outputWriter: buf,
				valuesFiles:  tc.valuesFiles,
				setValues:    tc.setValues,
			}
			require.NoError(t, opts.run(context.Background(), []string{dir}))

			out := buf.String()
			require.Contains(t, out, `kind: "int64"`)
			require.Contains(t, out, `resolved: "2"`)
			require.NotContains(t, out, `uint64`)
			require.NotContains(t, out, `fallback`)
		})
	}
}
