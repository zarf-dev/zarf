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
	_, err = regClient.Push(chartData, ociRef)
	require.NoError(t, err)

	// Serve a classic Helm repo index that points the chart at the OCI ref.
	index := fmt.Sprintf(`apiVersion: v1
entries:
  simple-chart:
  - apiVersion: v2
    name: simple-chart
    version: 1.0.0
    urls:
    - oci://%s
`, ociRef)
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
	require.FileExists(t, paths.Archive(chart.Name, chart.LegacyVersion))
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
	_, err = regClient.Push(chartData, fmt.Sprintf("%s/charts/simple-chart:1.0.0", regAddr))
	require.NoError(t, err)

	chart := api.Chart{
		Name:          "simple-chart",
		LegacyVersion: "archive-version",
		OCI: &api.OCISource{
			URL: fmt.Sprintf("oci://%s/charts/simple-chart", regAddr),
			Ref: &api.OCIRef{Tag: "1.0.0"},
		},
	}
	chartPath := t.TempDir()
	paths := layout.ChartPaths{ChartsDir: chartPath, ValuesDir: t.TempDir()}
	err = PackageChart(ctx, chart, paths, t.TempDir(), types.RemoteOptions{
		PlainHTTP:             true,
		InsecureSkipTLSVerify: true,
	})
	require.NoError(t, err)
	require.FileExists(t, paths.Archive(chart.Name, chart.LegacyVersion))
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

// TestDownloadPublishedChartFromOCIWithTagAndDigest reproduces helm/helm#33052
// without depending on an external chart registry.
func TestDownloadPublishedChartFromOCIWithTagAndDigest(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)

	ch := &chartv2.Chart{Metadata: &chartv2.Metadata{
		APIVersion: chartv2.APIVersionV2,
		Name:       "podinfo",
		Version:    "6.7.1",
	}}
	tgzPath, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	chartData, err := os.ReadFile(tgzPath)
	require.NoError(t, err)

	regAddr := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	regClient, err := registry.NewClient(registry.ClientOptPlainHTTP())
	require.NoError(t, err)
	taggedRef := fmt.Sprintf("%s/charts/podinfo:6.7.1", regAddr)
	pushed, err := regClient.Push(chartData, taggedRef)
	require.NoError(t, err)

	chart := api.Chart{
		Name:      "podinfo",
		Namespace: "podinfo",
		OCI: &api.OCISource{
			URL: "oci://" + taggedRef,
			Ref: &api.OCIRef{Digest: pushed.Manifest.Digest},
		},
	}
	paths := layout.ChartPaths{ChartsDir: t.TempDir(), ValuesDir: t.TempDir()}
	err = PackageChart(ctx, chart, paths, t.TempDir(), types.RemoteOptions{PlainHTTP: true})
	require.NoError(t, err)

	downloaded, err := os.ReadFile(paths.Archive(chart.Name, chart.LegacyVersion))
	require.NoError(t, err)
	require.Equal(t, chartData, downloaded)
}
