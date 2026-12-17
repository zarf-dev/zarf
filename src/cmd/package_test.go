// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cmd contains the CLI commands for Zarf.
package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	goyaml "github.com/goccy/go-yaml"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/feature"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/test/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPackageList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		outputFormat outputFormat
		file         string
	}{
		{
			name:         "json package list",
			outputFormat: outputJSON,
			file:         "expected.json",
		},
		{
			name:         "yaml package list",
			outputFormat: outputYAML,
			file:         "expected.yaml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			c := &cluster.Cluster{
				Clientset: fake.NewClientset(),
			}

			packages := []state.DeployedPackage{
				{
					Name: "package1",
					Data: v1alpha1.ZarfPackage{
						Metadata: v1alpha1.ZarfMetadata{
							Version: "0.42.0",
						},
					},
					DeployedComponents: []state.DeployedComponent{
						{
							Name: "component1",
						},
						{
							Name: "component2",
						},
					},
				},
				{
					Name:              "package2",
					NamespaceOverride: "test2",
					Data: v1alpha1.ZarfPackage{
						Metadata: v1alpha1.ZarfMetadata{
							Version: "1.0.0",
						},
					},
					DeployedComponents: []state.DeployedComponent{
						{
							Name: "component3",
						},
						{
							Name: "component4",
						},
					},
				},
			}

			for _, p := range packages {
				b, err := json.Marshal(p)
				require.NoError(t, err)
				secret := corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      strings.Join([]string{config.ZarfPackagePrefix, p.Name}, ""),
						Namespace: "zarf",
						Labels: map[string]string{
							state.ZarfPackageInfoLabel: p.Name,
						},
					},
					Data: map[string][]byte{
						"data": b,
					},
				}
				_, err = c.Clientset.CoreV1().Secrets("zarf").Create(ctx, &secret, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			buf := new(bytes.Buffer)
			listOpts := packageListOptions{
				outputFormat: tt.outputFormat,
				outputWriter: buf,
				cluster:      c,
			}
			err := listOpts.run(ctx, nil)
			require.NoError(t, err)
			b, err := os.ReadFile(filepath.Join("testdata", "package-list", tt.file))
			require.NoError(t, err)
			if tt.outputFormat == outputJSON {
				require.JSONEq(t, string(b), buf.String())
			}
			if tt.outputFormat == outputYAML {
				require.YAMLEq(t, string(b), buf.String())
			}
		})
	}
}

func TestPackageListFiltersByNamespaceOverride(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := &cluster.Cluster{Clientset: fake.NewClientset()}
	packages := []state.DeployedPackage{
		{
			Name: "package1",
		},
		{
			Name:              "package2",
			NamespaceOverride: "test2",
		},
	}

	for _, p := range packages {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		secret := corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      p.GetSecretName(),
				Namespace: state.ZarfNamespaceName,
				Labels:    map[string]string{state.ZarfPackageInfoLabel: p.Name},
			},
			Data: map[string][]byte{"data": b},
		}
		_, err = c.Clientset.CoreV1().Secrets(state.ZarfNamespaceName).Create(ctx, &secret, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	buf := new(bytes.Buffer)
	listOpts := packageListOptions{
		outputFormat:      outputJSON,
		outputWriter:      buf,
		cluster:           c,
		namespaceOverride: "test2",
	}
	require.NoError(t, listOpts.run(ctx, nil))
	require.JSONEq(t, `[
  {
    "package": "package2",
    "namespaceOverride": "test2",
    "version": "",
    "connectivity": "airgap",
    "components": null
  }
]`, buf.String())
}

func TestPackageListCommandAcceptsOptionalPackageName(t *testing.T) {
	t.Parallel()

	cmd := newPackageListCommand()

	require.Equal(t, "list [PACKAGE_NAME]", cmd.Use)
	require.NotNil(t, cmd.Args)
	require.Equal(t, "n", cmd.Flag("namespace").Shorthand)
	require.NoError(t, cmd.Args(cmd, []string{"package1"}))
	require.Error(t, cmd.Args(cmd, []string{"package1", "package2"}))
}

func TestPackageListNamedPackage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := &cluster.Cluster{Clientset: fake.NewClientset()}
	packages := []state.DeployedPackage{
		{
			Name: "package1",
			Data: v1alpha1.ZarfPackage{
				Metadata: v1alpha1.ZarfMetadata{Version: "0.42.0"},
			},
			DeployedComponents: []state.DeployedComponent{{Name: "component1"}},
		},
		{
			Name:              "package2",
			NamespaceOverride: "test2",
			Data: v1alpha1.ZarfPackage{
				Metadata: v1alpha1.ZarfMetadata{Version: "1.0.0"},
			},
			DeployedComponents: []state.DeployedComponent{{Name: "component2"}},
		},
	}

	for _, p := range packages {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		secret := corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      p.GetSecretName(),
				Namespace: state.ZarfNamespaceName,
				Labels:    map[string]string{state.ZarfPackageInfoLabel: p.Name},
			},
			Data: map[string][]byte{"data": b},
		}
		_, err = c.Clientset.CoreV1().Secrets(state.ZarfNamespaceName).Create(ctx, &secret, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	buf := new(bytes.Buffer)
	listOpts := packageListOptions{
		outputFormat: outputJSON,
		outputWriter: buf,
		cluster:      c,
	}
	require.NoError(t, listOpts.run(ctx, []string{"package1"}))
	require.JSONEq(t, `[
  {
    "package": "package1",
    "namespaceOverride": "",
    "version": "0.42.0",
    "connectivity": "airgap",
    "components": ["component1"]
  }
]`, buf.String())

	buf.Reset()
	listOpts.namespaceOverride = "test2"
	require.NoError(t, listOpts.run(ctx, []string{"package2"}))
	require.JSONEq(t, `[
  {
    "package": "package2",
    "namespaceOverride": "test2",
    "version": "1.0.0",
    "connectivity": "airgap",
    "components": ["component2"]
  }
]`, buf.String())

	listOpts.namespaceOverride = ""
	require.Error(t, listOpts.run(ctx, []string{"package2"}))
	require.Error(t, listOpts.run(ctx, []string{"missing"}))
}

func TestPackageInspectManifests(t *testing.T) {
	t.Parallel()
	// Some sub-cases exercise package-level values, which are gated behind the values feature.
	_ = feature.Set([]feature.Feature{{Name: feature.Values, Enabled: true}}) //nolint:errcheck

	tests := []struct {
		name           string
		definitionDir  string
		components     string
		expectedOutput string
		packageName    string
		setVariables   map[string]string
		valuesFiles    []string
		setValues      map[string]string
		kubeVersion    string
		expectedErr    string
	}{
		{
			name:           "manifest inspect",
			packageName:    "manifests",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest", "expected.yaml"),
			setVariables: map[string]string{
				"REPLICAS": "2",
			},
		},
		{
			name:           "manifest inspect, select component",
			components:     "httpd-local",
			packageName:    "manifests",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest", "expected-httpd-component.yaml"),
			setVariables: map[string]string{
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
			setVariables: map[string]string{
				"REPLICAS": "2",
				"PORT":     "8080",
				"LABEL":    "httpd",
			},
		},
		{
			name:           "manifest with values templating",
			packageName:    "manifest-with-values",
			definitionDir:  filepath.Join("testdata", "inspect-manifests", "manifest-with-values"),
			expectedOutput: filepath.Join("testdata", "inspect-manifests", "manifest-with-values", "expected.yaml"),
			valuesFiles:    []string{filepath.Join("testdata", "inspect-manifests", "manifest-with-values", "user-values.yaml")},
			setValues: map[string]string{
				"replicas": "5",
				"imageTag": "latest",
			},
		},
		{
			name:          "empty inspect",
			packageName:   "empty",
			definitionDir: filepath.Join("testdata", "inspect-manifests", "empty"),
			expectedErr:   "0 manifests found",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpdir := t.TempDir()

			// Create package
			createOpts := packageCreateOptions{
				confirm: true,
				output:  tmpdir,
			}
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			err := createOpts.run(cmd, []string{tc.definitionDir})
			require.NoError(t, err)

			// Inspect manifests
			buf := new(bytes.Buffer)
			opts := packageInspectManifestsOptions{
				outputWriter: buf,
				kubeVersion:  tc.kubeVersion,
				setVariables: tc.setVariables,
				valuesFiles:  tc.valuesFiles,
				setValues:    tc.setValues,
				components:   tc.components,
			}
			packagePath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-%s-%s.tar.zst", tc.packageName, runtime.GOARCH))
			testCmd := &cobra.Command{}
			testCmd.SetContext(context.Background())
			err = opts.run(testCmd, []string{packagePath})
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
func newYAMLFileServer(t *testing.T, path string) *httptest.Server {
	t.Helper()
	abs, err := filepath.Abs(path)
	require.NoError(t, err)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-yaml")
		http.ServeFile(w, r, abs)
	}))
}

type ValuesFilesTestData struct {
	name           string
	components     string
	definitionDir  string
	expectedOutput string
	packageName    string
	setVariables   map[string]string
	valuesFiles    []string
	setValues      map[string]string
	kubeVersion    string
	expectedErr    string
}

func TestPackageInspectValuesFiles(t *testing.T) {
	t.Parallel()
	// Some sub-cases exercise package-level values, which are gated behind the values feature.
	_ = feature.Set([]feature.Feature{{Name: feature.Values, Enabled: true}}) //nolint:errcheck

	tests := []ValuesFilesTestData{
		{
			name:           "chart inspect",
			packageName:    "chart",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart", "expected.yaml"),
			kubeVersion:    "1.25",
			setVariables: map[string]string{
				"REPLICAS":    "2",
				"DESCRIPTION": ".chart.variables takes priority",
				"PORT":        "8080",
			},
		},
		{
			name:           "chart inspect with one component",
			components:     "httpd-local",
			packageName:    "chart",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart", "expected-httpd-component.yaml"),
			kubeVersion:    "1.25",
			setVariables: map[string]string{
				"REPLICAS":    "2",
				"DESCRIPTION": ".chart.variables takes priority",
				"PORT":        "8080",
			},
		},
		{
			name:          "manifest inspect -> fail with no values-files",
			packageName:   "manifests",
			definitionDir: filepath.Join("testdata", "inspect-manifests", "manifest"),
			expectedErr:   "0 values files found",
		},
		{
			name:           "chart with values mapping",
			packageName:    "chart-with-values",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart-with-values"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart-with-values", "expected.yaml"),
			setVariables: map[string]string{
				"REPLICAS": "3",
			},
			valuesFiles: []string{filepath.Join("testdata", "inspect-values-files", "chart-with-values", "user-values.yaml")},
			setValues: map[string]string{
				"customField": "fromCLI",
			},
		},
		{
			// Same fixture as "chart with values mapping" but exercises a distinct precedence
			// subset: with no --values and no --set-variables, baked-in pkg.values survive
			// where --set-values does not override them.
			name:           "package-baked values overridden by --set-values",
			packageName:    "chart-with-values",
			definitionDir:  filepath.Join("testdata", "inspect-values-files", "chart-with-values"),
			expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart-with-values", "expected-baked.yaml"),
			setValues: map[string]string{
				"port": "9999",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkPackageValuesInspectFiles(t, tc)
		})
	}
}

func TestPackageInspectRemoteValuesFiles(t *testing.T) {
	// set up a test http server that serves test values file:
	remoteValuesFile := filepath.Join("testdata", "inspect-values-files", "chart-remote", "remote-values", "values.yaml")
	fileServer := newYAMLFileServer(t, remoteValuesFile)
	url := fileServer.URL + "/values.yaml"
	defer fileServer.Close()

	// Prepare zarf.yaml in-place in chart-remote by templating zarf-template.yaml
	srcDir := filepath.Join("testdata", "inspect-values-files", "chart-remote")
	tmplPath := filepath.Join(srcDir, "zarf-template.yaml")
	b, err := os.ReadFile(tmplPath)
	require.NoError(t, err)
	zarfContent := strings.ReplaceAll(string(b), "VALUES_YAML_URL", url)
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "zarf.yaml"), []byte(zarfContent), 0o644))
	test := ValuesFilesTestData{
		name:           "chart inspect with remote values URL",
		packageName:    "chart",
		definitionDir:  srcDir,
		expectedOutput: filepath.Join("testdata", "inspect-values-files", "chart-remote", "expected.yaml"),
		kubeVersion:    "1.25",
		setVariables:   map[string]string{},
	}

	checkPackageValuesInspectFiles(t, test)
}

func checkPackageValuesInspectFiles(t *testing.T, tc ValuesFilesTestData) {
	tmpdir := t.TempDir()
	// Create package
	createOpts := packageCreateOptions{
		confirm: true,
		output:  tmpdir,
	}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	err := createOpts.run(cmd, []string{tc.definitionDir})
	require.NoError(t, err)

	// Inspect values files
	buf := new(bytes.Buffer)
	opts := packageInspectValuesFilesOptions{
		outputWriter: buf,
		kubeVersion:  tc.kubeVersion,
		setVariables: tc.setVariables,
		valuesFiles:  tc.valuesFiles,
		setValues:    tc.setValues,
		components:   tc.components,
	}
	packagePath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-%s-%s.tar.zst", tc.packageName, runtime.GOARCH))
	testCmd := &cobra.Command{}
	testCmd.SetContext(context.Background())
	err = opts.run(testCmd, []string{packagePath})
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
}

// TestParseRegistryOverrides ensures that ordering is maintained for registry overrides.
func TestParseRegistryOverrides(t *testing.T) {
	t.Parallel()
	const intranetRegistry = "docker.example.com/repo"
	tests := []struct {
		name     string
		provided []string
		expected []images.RegistryOverride
	}{
		{
			name:     "single override",
			provided: []string{"docker.io=" + intranetRegistry},
			expected: []images.RegistryOverride{
				{Source: "docker.io", Override: intranetRegistry},
			},
		},
		{
			name: "multiple override",
			provided: []string{
				"docker.io=" + intranetRegistry,
				"registry1.dso.mil=" + intranetRegistry,
				"ghcr.io=" + intranetRegistry,
				"quay.io=" + intranetRegistry,
			},
			expected: []images.RegistryOverride{
				{Source: "registry1.dso.mil", Override: intranetRegistry},
				{Source: "quay.io", Override: intranetRegistry},
				{Source: "ghcr.io", Override: intranetRegistry},
				{Source: "docker.io", Override: intranetRegistry},
			},
		},
		{
			name: "prefix override",
			provided: []string{
				"docker.io/library=" + intranetRegistry,
				"docker.io=" + intranetRegistry,
			},
			expected: []images.RegistryOverride{
				{Source: "docker.io/library", Override: intranetRegistry},
				{Source: "docker.io", Override: intranetRegistry},
			},
		},
		{
			name: "multiple prefix override",
			provided: []string{
				"docker.io/library=" + intranetRegistry,
				"docker.io=" + intranetRegistry,
				"registry1.dso.mil/libary=" + intranetRegistry,
				"registry1.dso.mil=" + intranetRegistry,
			},
			expected: []images.RegistryOverride{
				{Source: "registry1.dso.mil/libary", Override: intranetRegistry},
				{Source: "registry1.dso.mil", Override: intranetRegistry},
				{Source: "docker.io/library", Override: intranetRegistry},
				{Source: "docker.io", Override: intranetRegistry},
			},
		},
		{
			name: "prefix override with multiple standard",
			provided: []string{
				"docker.io/library=" + intranetRegistry,
				"docker.io=" + intranetRegistry,
				"registry1.dso.mil=" + intranetRegistry,
				"ghcr.io=" + intranetRegistry,
				"quay.io=" + intranetRegistry,
			},
			expected: []images.RegistryOverride{
				{Source: "registry1.dso.mil", Override: intranetRegistry},
				{Source: "quay.io", Override: intranetRegistry},
				{Source: "ghcr.io", Override: intranetRegistry},
				{Source: "docker.io/library", Override: intranetRegistry},
				{Source: "docker.io", Override: intranetRegistry},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			result, err := parseRegistryOverrides(tc.provided)
			require.NoError(t, err)
			for index, element := range result {
				require.Equal(t, tc.expected[index], element, "Element at index failed to match: %d", index)
			}
		})
	}

	errorTests := []struct {
		name          string
		provided      []string
		errorContents string
	}{
		{
			name:          "error: invalid mapping",
			provided:      []string{"docker.io:" + intranetRegistry},
			errorContents: "registry override missing '='",
		},
		{
			name:          "error: invalid source",
			provided:      []string{"=" + intranetRegistry},
			errorContents: "registry override missing source",
		},
		{
			name:          "error: invalid override",
			provided:      []string{"docker.io="},
			errorContents: "registry override missing value",
		},
		{
			name:          "error: duplicate source",
			provided:      []string{"docker.io=" + intranetRegistry, "docker.io=" + intranetRegistry},
			errorContents: "registry override has duplicate source: existing index 0, new index 1, source docker.io",
		},
	}

	for _, tc := range errorTests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseRegistryOverrides(tc.provided)
			require.ErrorContains(t, err, tc.errorContents)
		})
	}
}

func TestPackageInspectDocumentation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		definitionDir string
		packageName   string
		keys          []string
		expectedFiles []string
		expectedErr   string
	}{
		{
			name:          "documentation inspect - all files",
			packageName:   "documentation",
			definitionDir: filepath.Join("testdata", "inspect-documentation", "simple"),
			keys:          []string{},
			expectedFiles: []string{"README.md", "CONTRIBUTE.md"},
		},
		{
			name:          "documentation inspect - specific key",
			packageName:   "documentation",
			definitionDir: filepath.Join("testdata", "inspect-documentation", "simple"),
			keys:          []string{"readme"},
			expectedFiles: []string{"README.md"},
		},
		{
			name:          "documentation inspect - nonexistent key",
			packageName:   "documentation",
			definitionDir: filepath.Join("testdata", "inspect-documentation", "simple"),
			keys:          []string{"nonexistent"},
			expectedErr:   "attachment key nonexistent not found in package",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			tmpdir := t.TempDir()

			// Create package
			createOpts := packageCreateOptions{
				confirm: true,
				output:  tmpdir,
			}
			cmd := &cobra.Command{}
			cmd.SetContext(ctx)
			err := createOpts.run(cmd, []string{tc.definitionDir})
			require.NoError(t, err)

			// Inspect documentation
			outputDir := filepath.Join(tmpdir, "extracted")
			opts := packageInspectDocumentationOptions{
				keys:      tc.keys,
				outputDir: outputDir,
			}
			packagePath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-%s-%s.tar.zst", tc.packageName, runtime.GOARCH))

			// Create a cobra command with context for the run method
			inspectCmd := &cobra.Command{}
			inspectCmd.SetContext(ctx)
			err = opts.run(inspectCmd, []string{packagePath})

			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)

			// Validate extracted files
			extractedDir := filepath.Join(outputDir, fmt.Sprintf("%s-documentation", tc.packageName))
			for _, file := range tc.expectedFiles {
				require.FileExists(t, filepath.Join(extractedDir, file))
			}
		})
	}
}

// newTestViper returns a viper instance configured the same way as initViper
// but without reading any config file, suitable for unit tests.
func newTestViper() *viper.Viper {
	v := viper.New()
	v.SetEnvPrefix("zarf")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	setDefaults(v)
	return v
}

func TestPackagePublishMaxChunkSize(t *testing.T) {
	v := newTestViper()
	flag := newPackagePublishCommand(v, &architectureOptions{}).Flags().Lookup("max-chunk-size")
	require.NotNil(t, flag)
	require.Equal(t, "0", flag.DefValue)

	v.Set(VPkgPublishMaxChunkSize, 50)
	require.Equal(t, "50", newPackagePublishCommand(v, &architectureOptions{}).Flags().Lookup("max-chunk-size").DefValue)

	cmd := newPackagePublishCommand(newTestViper(), &architectureOptions{})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{filepath.Join(t.TempDir(), "package.tar.zst"), "oci://example.com/packages", "--max-chunk-size=-1"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "--max-chunk-size cannot be negative")
}

func TestPackagePublishMaxLayerSize(t *testing.T) {
	v := newTestViper()
	flag := newPackagePublishCommand(v, &architectureOptions{}).Flags().Lookup("max-layer-size")
	require.NotNil(t, flag)
	require.Equal(t, "0", flag.DefValue)

	v.Set(VPkgPublishMaxLayerSize, 1024)
	require.Equal(t, "1024", newPackagePublishCommand(v, &architectureOptions{}).Flags().Lookup("max-layer-size").DefValue)

	for _, tc := range []struct {
		name    string
		source  string
		value   string
		wantErr string
	}{
		{name: "negative", source: filepath.Join(t.TempDir(), "package.tar.zst"), value: "-1", wantErr: "--max-layer-size cannot be negative"},
		{name: "OCI source", source: "oci://example.com/packages/demo:1.0.0", value: "1", wantErr: "--max-layer-size cannot be used when publishing from an OCI source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newPackagePublishCommand(newTestViper(), &architectureOptions{})
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true
			cmd.SetArgs([]string{tc.source, "oci://example.org/packages", "--max-layer-size=" + tc.value})
			require.ErrorContains(t, cmd.ExecuteContext(t.Context()), tc.wantErr)
		})
	}
}

func TestPackageCreateMaxChunkSize(t *testing.T) {
	v := newTestViper()
	flag := newPackageCreateCommand(v, &architectureOptions{}).Flags().Lookup("max-chunk-size")
	require.NotNil(t, flag)
	require.Equal(t, "0", flag.DefValue)

	v.Set(VPkgCreateMaxChunkSize, 50)
	require.Equal(t, "50", newPackageCreateCommand(v, &architectureOptions{}).Flags().Lookup("max-chunk-size").DefValue)

	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "negative", args: []string{"--output=oci://example.com/packages", "--max-chunk-size=-1"}, wantErr: "--max-chunk-size cannot be negative"},
		{name: "local output", args: []string{"--output=" + t.TempDir(), "--max-chunk-size=1"}, wantErr: "--max-chunk-size requires an oci:// output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newPackageCreateCommand(newTestViper(), &architectureOptions{})
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true
			cmd.SetArgs(append([]string{t.TempDir()}, tc.args...))
			require.ErrorContains(t, cmd.ExecuteContext(t.Context()), tc.wantErr)
		})
	}
}

func TestSignConfirmNotViperBound(t *testing.T) {
	t.Parallel()
	v := newTestViper()
	cmd := newPackageSignCommand(v, nil)
	f := cmd.Flags().Lookup("confirm")
	require.NotNil(t, f)
	require.Equal(t, "false", f.DefValue, "--confirm must default to false and must not be bound to viper")
}

func TestComponentPublishConfirm(t *testing.T) {
	t.Parallel()

	cmd := newComponentPublishCommand(newTestViper())
	flag := cmd.Flags().Lookup("confirm")
	require.NotNil(t, flag)
	require.Equal(t, "false", flag.DefValue)

	o := componentPublishOptions{confirm: true}
	signOpts := o.buildSignManifestOptions(nil, newTestViper(), VPkgSignTlogUpload, o.confirm)
	require.True(t, signOpts.SkipConfirmation)
}

func TestSignTlogUploadNotDefaulted(t *testing.T) {
	t.Parallel()
	v := newTestViper()
	// VPkgSignTlogUpload has no SetDefault, so IsSet must be false when no env/config
	// is present. If it were true, the keyless safety guard (which checks IsSet) would
	// always treat the user as having explicitly opted out.
	require.False(t, v.IsSet(VPkgSignTlogUpload),
		"VPkgSignTlogUpload must not have a viper default; the keyless safety guard relies on IsSet() being false when the user has not configured the key")
}

func TestSignTlogUploadEnvRespected(t *testing.T) {
	t.Setenv("ZARF_PACKAGE_SIGN_TLOG_UPLOAD", "false")
	v := newTestViper()
	// With the env var set, IsSet must be true so the guard treats it as an explicit opt-out.
	require.True(t, v.IsSet(VPkgSignTlogUpload))
	require.False(t, v.GetBool(VPkgSignTlogUpload))

	cmd := newPackageSignCommand(v, nil)
	f := cmd.Flags().Lookup("tlog-upload")
	require.Equal(t, "false", f.DefValue, "env var must flow through to flag default")
}

func TestPackageSigningTlogUploadNotDefaulted(t *testing.T) {
	t.Parallel()

	v := newTestViper()
	for _, key := range []string{VPkgCreateTlogUpload, VPkgSignTlogUpload} {
		require.Falsef(t, v.IsSet(key), "%s must not have a default; IsSet distinguishes an explicit opt-out", key)
	}
}

func TestPackageSigningTlogUpload(t *testing.T) {
	t.Parallel()

	t.Run("keyless defaults tlog upload", func(t *testing.T) {
		opts := (&packageSigningFlags{keyless: true}).buildSignBlobOptions(nil, newTestViper(), VPkgCreateTlogUpload, false, false)
		require.NotNil(t, opts)
		require.True(t, opts.TlogUpload)
	})
	t.Run("CLI tlog opt-out is honored", func(t *testing.T) {
		cmd := &cobra.Command{}
		cmd.Flags().Bool("tlog-upload", false, "")
		require.NoError(t, cmd.Flags().Set("tlog-upload", "false"))
		opts := (&packageSigningFlags{keyless: true}).buildSignBlobOptions(cmd, newTestViper(), VPkgCreateTlogUpload, false, false)
		require.NotNil(t, opts)
		require.False(t, opts.TlogUpload)
	})
	t.Run("config tlog opt-out is honored", func(t *testing.T) {
		v := newTestViper()
		v.Set(VPkgCreateTlogUpload, false)
		opts := (&packageSigningFlags{keyless: true}).buildSignBlobOptions(nil, v, VPkgCreateTlogUpload, false, false)
		require.NotNil(t, opts)
		require.False(t, opts.TlogUpload)
	})
}

func TestPackageSigningModeGuard(t *testing.T) {
	t.Parallel()

	for _, flags := range []packageSigningFlags{
		{identityToken: "token"},
		{signingKeyPath: "key"},
		{keyless: true},
	} {
		opts := flags.buildSignBlobOptions(nil, newTestViper(), VPkgCreateTlogUpload, false, false)
		require.NotNil(t, opts)
		if flags.signingKeyPath != "" || flags.keyless {
			require.NoError(t, flags.validateSigningMode())
			continue
		}
		require.EqualError(t, flags.validateSigningMode(), "--signing-key is required (or pass --keyless for Sigstore keyless flow)")
	}
}

func TestBuildSignBlobOptions(t *testing.T) {
	t.Parallel()

	t.Run("no signing inputs leaves the package unsigned", func(t *testing.T) {
		opts := (&packageSigningFlags{}).buildSignBlobOptions(nil, newTestViper(), VPkgCreateTlogUpload, false, false)
		require.Nil(t, opts)
	})

	t.Run("keyless requests signing with defaults", func(t *testing.T) {
		opts := (&packageSigningFlags{keyless: true}).buildSignBlobOptions(nil, newTestViper(), VPkgCreateTlogUpload, false, false)
		expected := signing.DefaultSignBlobOptions()
		expected.TlogUpload = true
		expected.OIDC.ClientID = ""
		require.Equal(t, &expected, opts)
	})
}

func TestPackageSigningModeGuardRejectsViperConflicts(t *testing.T) {
	t.Parallel()

	for name, keys := range map[string]packageSigningViperKeys{
		"package create": {
			signingKey: VPkgCreateSigningKey,
			keyless:    VPkgCreateKeyless,
		},
		"package sign and component commands": {
			signingKey: VPkgSignSigningKey,
			keyless:    VPkgSignKeyless,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := newTestViper()
			v.Set(keys.signingKey, "configured-key")
			v.Set(keys.keyless, true)
			var flags packageSigningFlags
			newSigningFlagSet(v, &flags, keys, "", "")

			require.True(t, flags.keyless)
			require.Equal(t, "configured-key", flags.signingKeyPath)
			require.EqualError(t, flags.validateSigningMode(), "--keyless cannot be used with --signing-key")
		})
	}
}

func TestVerifyInsecureIgnoreTlogDefaultTrue(t *testing.T) {
	t.Parallel()
	v := newTestViper()
	// VPkgInsecureIgnoreTlog has no SetDefault (removed so that IsSet works correctly
	// for the keyless guard). The flag must still default to true for air-gap compat.
	require.False(t, v.IsSet(VPkgInsecureIgnoreTlog),
		"VPkgInsecureIgnoreTlog must not have a viper default; the keyless guard relies on IsSet() being false when the user has not configured the key")

	cmd := newPackageVerifyCommand(v, nil)
	f := cmd.Flags().Lookup("insecure-ignore-tlog")
	require.Equal(t, "true", f.DefValue, "flag must still default to true for air-gap compat when no config is provided")
}

func TestVerifyInsecureIgnoreTlogEnvRespected(t *testing.T) {
	t.Setenv("ZARF_PACKAGE_INSECURE_IGNORE_TLOG", "false")
	v := newTestViper()
	// With the env var set, IsSet must be true so the keyless guard treats it as explicit.
	require.True(t, v.IsSet(VPkgInsecureIgnoreTlog))
	require.False(t, v.GetBool(VPkgInsecureIgnoreTlog))

	cmd := newPackageVerifyCommand(v, nil)
	f := cmd.Flags().Lookup("insecure-ignore-tlog")
	require.Equal(t, "false", f.DefValue, "env var must flow through to flag default")
}

func TestBuildVerifyBlobOptions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		identity        string
		identityRegexp  string
		flagTlogChanged bool // simulate --insecure-ignore-tlog being explicitly passed
		viperTlogSet    bool // simulate ZARF_PACKAGE_INSECURE_IGNORE_TLOG env var
		wantIgnoreTlog  bool
	}{
		{
			name:           "no identity: IgnoreTlog stays at flag default (true)",
			wantIgnoreTlog: true,
		},
		{
			name:           "identity set, no explicit override: tlog forced on",
			identity:       "user@example.com",
			wantIgnoreTlog: false,
		},
		{
			name:           "identity regexp set, no explicit override: tlog forced on",
			identityRegexp: ".*@example\\.com",
			wantIgnoreTlog: false,
		},
		{
			name:            "identity set, flag explicitly changed: override honored",
			identity:        "user@example.com",
			flagTlogChanged: true,
			wantIgnoreTlog:  true,
		},
		{
			name:           "identity set, viper key set: override honored",
			identity:       "user@example.com",
			viperTlogSet:   true,
			wantIgnoreTlog: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			v := newTestViper()
			if tc.viperTlogSet {
				v.Set(VPkgInsecureIgnoreTlog, true)
			}

			// Use a real command with the verify flag set registered so that
			// cmd.Flags().Changed works correctly.
			var f packageVerifyFlags
			cmd := &cobra.Command{}
			cmd.Flags().AddFlagSet(newVerifyFlagSet(v, &f))

			f.certificateIdentity = tc.identity
			f.certificateIdentityRegexp = tc.identityRegexp

			if tc.flagTlogChanged {
				require.NoError(t, cmd.Flags().Set("insecure-ignore-tlog", "true"))
			}

			opts := f.buildVerifyBlobOptions(cmd, v)
			require.Equal(t, tc.wantIgnoreTlog, opts.CommonVerifyOptions.IgnoreTlog)
		})
	}
}

func TestValidateVerifyInputs(t *testing.T) {
	t.Parallel()
	identity := []string{"--certificate-identity", "signer@example.com"}
	issuer := []string{"--certificate-oidc-issuer", "https://accounts.google.com"}
	keyless := append(slices.Clone(identity), issuer...)

	tests := []struct {
		name    string
		args    []string
		config  map[string]any
		wantErr string
	}{
		{name: "no verification input"},
		{name: "key", args: []string{"--key", "cosign.pub"}},
		{name: "identity and issuer", args: keyless},
		{name: "identity regexp and issuer regexp", args: []string{"--certificate-identity-regexp", ".*", "--certificate-oidc-issuer-regexp", ".*"}},
		{name: "issuer without identity", args: issuer, wantErr: "must be provided together"},
		{name: "issuer regexp without identity", args: []string{"--certificate-oidc-issuer-regexp", ".*"}, wantErr: "must be provided together"},
		{name: "identity without issuer", args: identity, wantErr: "must be provided together"},
		{name: "issuer without identity from config", config: map[string]any{VPkgCertificateOIDCIssuer: "https://accounts.google.com"}, wantErr: "must be provided together"},
		{name: "identity from config and issuer from flag", args: issuer, config: map[string]any{VPkgCertificateIdentity: "signer@example.com"}},
		{name: "empty key", args: []string{"--key", ""}, wantErr: "--key was set to an empty value"},
		{name: "empty identity", args: append([]string{"--certificate-identity", ""}, issuer...), wantErr: "--certificate-identity was set to an empty value"},
		{name: "empty trusted root", args: append([]string{"--trusted-root", ""}, keyless...), wantErr: "--trusted-root was set to an empty value"},
		{name: "trusted root without material", args: []string{"--trusted-root", "root.json"}, wantErr: "require --key or --certificate-identity"},
		{name: "trusted root with key", args: []string{"--trusted-root", "root.json", "--key", "cosign.pub"}},
		{name: "trusted root from config without material", config: map[string]any{VPkgTrustedRoot: "root.json"}},
		{name: "signed timestamps without material", args: []string{"--use-signed-timestamps"}, wantErr: "require --key or --certificate-identity"},
		{name: "signed timestamps disabled without material", args: []string{"--use-signed-timestamps=false"}},
		{name: "tlog required without material", args: []string{"--insecure-ignore-tlog=false"}, wantErr: "require --key or --certificate-identity"},
		{name: "tlog ignored without material", args: []string{"--insecure-ignore-tlog=true"}},
		{name: "tlog required with keyless material", args: append([]string{"--insecure-ignore-tlog=false"}, keyless...)},
		{name: "never skips validation", args: append([]string{"--verify=never", "--key", ""}, issuer...)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := newTestViper()
			for k, val := range tc.config {
				v.Set(k, val)
			}
			var f packageVerifyFlags
			cmd := &cobra.Command{}
			cmd.SetContext(t.Context())
			cmd.Flags().AddFlagSet(newVerifyFlagSet(v, &f))
			require.NoError(t, cmd.ParseFlags(tc.args))

			err := f.validateVerifyInputs(cmd)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestSkeletonImportExample(t *testing.T) {
	t.Parallel()
	ref := testutil.OCIReference(t, "localhost:5000", "skeletons/test", "0.0.1", "")
	pkg := api.Package{Components: []api.Component{{Name: "first"}, {Name: "second", Description: "not copied"}}}

	data, err := goyaml.Marshal(skeletonImportExample(pkg, ref))
	require.NoError(t, err)

	expected := `- name: import-first
  required: true
  import:
    name: first
    url: oci://localhost:5000/skeletons/test:0.0.1
- name: import-second
  required: true
  import:
    name: second
    url: oci://localhost:5000/skeletons/test:0.0.1
`
	require.Equal(t, expected, string(data))
}
