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
