// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package test provides e2e tests for Zarf.
package test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestComponentPublish(t *testing.T) {
	componentPath := filepath.Join("src", "test", "packages", "15-component-publish-v1beta1", "component.yaml")

	registryURL := testutil.SetupInMemoryRegistryDynamic(testutil.TestContext(t), t)
	privateKey := filepath.Join("src", "test", "packages", "zarf-test.prv-key")
	publicKey := filepath.Join("src", "test", "packages", "zarf-test.pub")
	stdOut, stdErr, err := e2e.Zarf(t, "component", "publish", componentPath, registryURL, "--plain-http", "--signing-key", privateKey)
	require.NoError(t, err, stdOut, stdErr)

	componentSource := registryURL + "/published-component:0.0.1"
	t.Run("verify published signature", func(t *testing.T) {
		stdOut, stdErr, err := e2e.Zarf(t, "component", "verify", componentSource, "--plain-http", "--key", publicKey)
		require.NoError(t, err, stdOut, stdErr)
		require.Contains(t, stdErr, "component signature verification")
		require.Contains(t, stdErr, "PASSED")
	})

	t.Run("re-sign published component", func(t *testing.T) {
		secondPrivateKey := filepath.Join("src", "pkg", "packager", "testdata", "publish", "cosign.key")
		secondPublicKey := filepath.Join("src", "pkg", "packager", "testdata", "publish", "cosign.pub")
		stdOut, stdErr, err := e2e.Zarf(t, "component", "sign", componentSource, "--plain-http",
			"--signing-key", secondPrivateKey, "--signing-key-pass", "password", "--confirm")
		require.NoError(t, err, stdOut, stdErr)

		stdOut, stdErr, err = e2e.Zarf(t, "component", "verify", componentSource, "--plain-http", "--key", secondPublicKey)
		require.NoError(t, err, stdOut, stdErr)
		require.Contains(t, stdErr, "component signature verification")
		require.Contains(t, stdErr, "PASSED")
	})

	t.Run("remote import content", func(t *testing.T) {
		packageDir := t.TempDir()
		packageTemplatePath := filepath.Join("src", "test", "packages", "15-component-publish-v1beta1", "zarf.tpl.yaml")
		packageTemplate, err := os.ReadFile(packageTemplatePath)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(packageDir, "zarf.tpl.yaml"), packageTemplate, 0o600))
		stdOut, stdErr, err := e2e.ZarfInDir(t, packageDir, "dev", "template", "--set", "registryURL="+registryURL)
		require.NoError(t, err, stdOut, stdErr)

		packageOutput := t.TempDir()
		stdOut, stdErr, err = e2e.Zarf(t, "package", "create", packageDir, "-o", packageOutput, "--plain-http", "--skip-sbom", "--confirm")
		require.NoError(t, err, stdOut, stdErr)

		packagePath := filepath.Join(packageOutput, fmt.Sprintf("zarf-package-component-remote-import-%s.tar.zst", e2e.Arch))
		pkgLayout, err := layout.LoadFromTar(t.Context(), packagePath, layout.PackageLayoutOptions{})
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(pkgLayout.GetImageDirPath(), "index.json"))

		componentExtractDir := t.TempDir()
		chartsDir, err := pkgLayout.GetComponentDir(t.Context(), componentExtractDir, "imported-component", layout.ChartsComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(chartsDir, "local-chart.tgz"))

		valuesDir, err := pkgLayout.GetComponentDir(t.Context(), componentExtractDir, "imported-component", layout.ValuesComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(valuesDir, "local-chart-0"))

		filesDir, err := pkgLayout.GetComponentDir(t.Context(), componentExtractDir, "imported-component", layout.FilesComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(filesDir, "0", "local-file.txt"))

		manifestsDir, err := pkgLayout.GetComponentDir(t.Context(), componentExtractDir, "imported-component", layout.ManifestsComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(manifestsDir, "local-manifest-0.yaml"))
		require.FileExists(t, filepath.Join(manifestsDir, "kustomization-local-kustomization-0.yaml"))
	})
}
