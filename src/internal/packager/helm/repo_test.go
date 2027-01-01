// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package helm contains operations for working with helm charts.
package helm

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/registry"
	repov1 "helm.sh/helm/v4/pkg/repo/v1"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

// TestDownloadPublishedChartResolvesToOCI covers a classic Helm repository whose
// index redirects a chart to an OCI reference (as Bitnami's does). Helm's
// downloader requires a registry client to resolve an OCI ref, so Zarf must
// provision one even though the chart URL is a plain HTTP repository.
func TestDownloadPublishedChartResolvesToOCI(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)

	// Package a minimal chart into a tarball to push to the registry.
	ch := &chartv2.Chart{Metadata: &chartv2.Metadata{
		APIVersion: chartv2.APIVersionV1,
		Name:       "simple-chart",
		Version:    "1.0.0",
	}}
	tgzPath, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	chartData, err := os.ReadFile(tgzPath)
	require.NoError(t, err)

	// Push the chart to an in-memory OCI registry over plain HTTP.
	regAddr := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	regClient, err := registry.NewClient(registry.ClientOptPlainHTTP())
	require.NoError(t, err)
	ociRef := fmt.Sprintf("%s/charts/simple-chart:1.0.0", regAddr)
	pushed, err := regClient.Push(chartData, ociRef)
	require.NoError(t, err)

	// Serve a classic Helm repo index that points the chart at the OCI ref.
	index := fmt.Sprintf(`apiVersion: v1
entries:
  simple-chart:
  - apiVersion: v2
    name: simple-chart
    version: 1.0.0
    urls:
    - oci://%s@%s
`, ociRef, pushed.Manifest.Digest)
	mux := http.NewServeMux()
	mux.HandleFunc("/index.yaml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(index)) //nolint:errcheck
	})
	repoSrv := httptest.NewServer(mux)
	defer repoSrv.Close()

	chart := api.Chart{
		Name:           "simple-chart",
		LegacyVersion:  "archive-version",
		HelmRepository: &api.HelmRepositorySource{URL: repoSrv.URL, Version: "1.0.0"},
	}
	chartPath := t.TempDir()
	paths := layout.ChartPaths{ChartsDir: chartPath, ValuesDir: t.TempDir()}
	err = PackageChart(ctx, chart, paths, t.TempDir(), types.RemoteOptions{
		PlainHTTP:             true,
		InsecureSkipTLSVerify: true,
	})
	require.NoError(t, err)
	downloaded, err := os.ReadFile(paths.Archive(chart.Name, chart.LegacyVersion))
	require.NoError(t, err)
	require.Equal(t, chartData, downloaded)
}

// TestDownloadPublishedChart_privateRepo covers a repository that requires the
// credentials from the Helm repo config, which must be found even if only one of
// the two URLs has a trailing slash.
func TestDownloadPublishedChart_privateRepo(t *testing.T) {
	ch := &chartv2.Chart{Metadata: &chartv2.Metadata{
		APIVersion: chartv2.APIVersionV1,
		Name:       "simple-chart",
		Version:    "1.0.0",
	}}
	tgzPath, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	chartData, err := os.ReadFile(tgzPath)
	require.NoError(t, err)

	index := `apiVersion: v1
entries:
  simple-chart:
  - apiVersion: v2
    name: simple-chart
    version: 1.0.0
    urls:
    - simple-chart-1.0.0.tgz
`
	mux := http.NewServeMux()
	mux.HandleFunc("/charts/index.yaml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(index)) //nolint:errcheck
	})
	mux.HandleFunc("/charts/simple-chart-1.0.0.tgz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(chartData) //nolint:errcheck
	})
	repoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "user" || password != "pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer repoSrv.Close()
	repoURL := repoSrv.URL + "/charts"

	tests := []struct {
		name          string
		configuredURL string
		chartURL      string
	}{
		{name: "same url", configuredURL: repoURL, chartURL: repoURL},
		{name: "trailing slash in the chart url", configuredURL: repoURL, chartURL: repoURL + "/"},
		{name: "trailing slash in the configured url", configuredURL: repoURL + "/", chartURL: repoURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			repoFile := repov1.NewFile()
			repoFile.Add(&repov1.Entry{Name: "private", URL: tt.configuredURL, Username: "user", Password: "pass"})
			repoConfig := filepath.Join(t.TempDir(), "repositories.yaml")
			require.NoError(t, repoFile.WriteFile(repoConfig, 0o600))
			t.Setenv("HELM_REPOSITORY_CONFIG", repoConfig)

			chart := api.Chart{
				Name:           "simple-chart",
				LegacyVersion:  "1.0.0",
				HelmRepository: &api.HelmRepositorySource{URL: tt.chartURL, Version: "1.0.0"},
			}
			paths := layout.ChartPaths{ChartsDir: t.TempDir(), ValuesDir: t.TempDir()}
			err := PackageChart(ctx, chart, paths, t.TempDir(), types.RemoteOptions{})
			require.NoError(t, err)
			downloaded, err := os.ReadFile(paths.Archive(chart.Name, chart.LegacyVersion))
			require.NoError(t, err)
			require.Equal(t, chartData, downloaded)
		})
	}
}

func TestFindRepoEntry(t *testing.T) {
	t.Parallel()

	const gitlabURL = "https://gitlab.example.com/api/v4/projects/group%2Fproject/packages/helm/stable"
	tests := []struct {
		name           string
		configuredURLs []string
		repoURL        string
		// expected is the index of the entry in configuredURLs, or -1 for none
		expected int
	}{
		{
			name:           "same url",
			configuredURLs: []string{"https://example.com/other", "https://example.com/charts"},
			repoURL:        "https://example.com/charts",
			expected:       1,
		},
		{
			name:           "trailing slash in the chart url",
			configuredURLs: []string{"https://example.com/charts"},
			repoURL:        "https://example.com/charts/",
			expected:       0,
		},
		{
			name:           "trailing slash in the configured url",
			configuredURLs: []string{"https://example.com/"},
			repoURL:        "https://example.com",
			expected:       0,
		},
		{
			name:           "trailing slash after an encoded path",
			configuredURLs: []string{gitlabURL},
			repoURL:        gitlabURL + "/",
			expected:       0,
		},
		{
			name:           "exact url takes precedence",
			configuredURLs: []string{"https://example.com/charts", "https://example.com/charts/"},
			repoURL:        "https://example.com/charts",
			expected:       0,
		},
		{
			name:           "last entry with the same url is used",
			configuredURLs: []string{"https://example.com/charts", "https://example.com/charts"},
			repoURL:        "https://example.com/charts",
			expected:       1,
		},
		{
			name:           "invalid configured url is skipped",
			configuredURLs: []string{"https://example.com/charts", "https://example.com/%zz"},
			repoURL:        "https://example.com/charts/",
			expected:       0,
		},
		{
			name: "different repositories",
			configuredURLs: []string{
				"http://example.com/charts",
				"https://example.com:8443/charts",
				"https://charts.example.com/charts",
				"https://example.com/charts/stable",
				"https://example.com",
			},
			repoURL:  "https://example.com/charts/",
			expected: -1,
		},
		{
			name:     "no repositories",
			repoURL:  "https://example.com/charts",
			expected: -1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var entries []*repov1.Entry
			for _, url := range tt.configuredURLs {
				entries = append(entries, &repov1.Entry{URL: url})
			}
			entry := findRepoEntry(entries, tt.repoURL)
			if tt.expected == -1 {
				require.Nil(t, entry)
				return
			}
			require.Same(t, entries[tt.expected], entry)
		})
	}
}

func TestDownloadPublishedChartFromOCI(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)

	// Package a minimal chart into a tarball to push to the registry.
	ch := &chartv2.Chart{Metadata: &chartv2.Metadata{
		APIVersion: chartv2.APIVersionV1,
		Name:       "simple-chart",
		Version:    "1.0.0",
	}}
	tgzPath, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	chartData, err := os.ReadFile(tgzPath)
	require.NoError(t, err)

	// Push the chart to an in-memory OCI registry over plain HTTP.
	regAddr := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	regClient, err := registry.NewClient(registry.ClientOptPlainHTTP())
	require.NoError(t, err)
	pushed, err := regClient.Push(chartData, fmt.Sprintf("%s/charts/simple-chart:1.0.0", regAddr))
	require.NoError(t, err)

	ch.Metadata.Version = "2.0.0"
	otherPath, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	otherData, err := os.ReadFile(otherPath)
	require.NoError(t, err)
	other, err := regClient.Push(otherData, fmt.Sprintf("%s/charts/simple-chart:2.0.0", regAddr))
	require.NoError(t, err)

	baseURL := fmt.Sprintf("oci://%s/charts/simple-chart", regAddr)
	for _, tc := range []struct {
		name    string
		url     string
		ref     api.OCIRef
		wantErr string
	}{
		{name: "tag", url: baseURL, ref: api.OCIRef{Tag: "1.0.0"}},
		{name: "digest", url: baseURL, ref: api.OCIRef{Digest: pushed.Manifest.Digest}},
		{name: "tag and digest", url: baseURL + ":1.0.0", ref: api.OCIRef{Digest: pushed.Manifest.Digest}},
		{name: "mismatched tag and digest", url: baseURL + ":1.0.0", ref: api.OCIRef{Digest: other.Manifest.Digest}, wantErr: "chart reference digest mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			chart := api.Chart{
				Name:          "simple-chart",
				LegacyVersion: "archive-version",
				OCI:           &api.OCISource{URL: tc.url, Ref: &tc.ref},
			}
			paths := layout.ChartPaths{ChartsDir: t.TempDir(), ValuesDir: t.TempDir()}
			cachePath := t.TempDir()
			// A pre-fix Helm cache can contain unrelated chart bytes under a manifest
			// digest. Digest-pinned downloads must not consume that entry.
			cacheDir := filepath.Join(cachePath, contentCachePath, pushed.Manifest.Digest[7:9])
			require.NoError(t, os.MkdirAll(cacheDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(cacheDir, pushed.Manifest.Digest[7:]+".chart"), otherData, 0o600))

			err := PackageChart(ctx, chart, paths, cachePath, types.RemoteOptions{
				PlainHTTP:             true,
				InsecureSkipTLSVerify: true,
			})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			downloaded, err := os.ReadFile(paths.Archive(chart.Name, chart.LegacyVersion))
			require.NoError(t, err)
			require.Equal(t, chartData, downloaded)
		})
	}
}

func TestLocalChartSourcesMaterializeSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows symlink creation requires elevated privileges")
	}

	t.Run("relative chart archive", func(t *testing.T) {
		sourceDir := t.TempDir()
		target, err := chartutil.Save(&chartv2.Chart{Metadata: &chartv2.Metadata{
			APIVersion: chartv2.APIVersionV1,
			Name:       "chart",
			Version:    "1.0.0",
		}}, sourceDir)
		require.NoError(t, err)

		source := filepath.Join(sourceDir, "selected.tgz")
		require.NoError(t, os.Symlink(filepath.Base(target), source))

		paths := layout.ChartPaths{ChartsDir: t.TempDir(), ValuesDir: t.TempDir()}
		chart := api.Chart{
			Name:          "chart",
			LegacyVersion: "1.0.0",
			Local:         &api.LocalSource{Path: source},
		}
		require.NoError(t, PackageChartFromLocalFiles(testutil.TestContext(t), chart, paths, t.TempDir(), types.RemoteOptions{}))

		destination := paths.Archive(chart.Name, chart.LegacyVersion)
		info, err := os.Lstat(destination)
		require.NoError(t, err)
		require.Zero(t, info.Mode()&os.ModeSymlink)
		_, loaded, err := loadAndValidateChart(destination)
		require.NoError(t, err)
		require.Equal(t, "chart", loaded.Metadata.Name)
	})

	t.Run("values file", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "target-values.yaml")
		require.NoError(t, os.WriteFile(target, []byte("value: materialized\n"), 0o600))
		source := filepath.Join(t.TempDir(), "source-values.yaml")
		require.NoError(t, os.Symlink(target, source))

		paths := layout.ChartPaths{ChartsDir: t.TempDir(), ValuesDir: t.TempDir()}
		chart := api.Chart{
			Name:          "chart",
			LegacyVersion: "1.0.0",
			ValuesFiles:   []api.ValuesFile{{Path: source}},
		}
		require.NoError(t, packageValues(testutil.TestContext(t), chart, paths))

		destination := paths.ValuesFile(chart.Name, chart.LegacyVersion, 0)
		info, err := os.Lstat(destination)
		require.NoError(t, err)
		require.Zero(t, info.Mode()&os.ModeSymlink)
		content, err := os.ReadFile(destination)
		require.NoError(t, err)
		require.Equal(t, "value: materialized\n", string(content))
	})
}
