// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package test provides e2e tests for Zarf.
package test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

type PullInspectTestSuite struct {
	suite.Suite
	*require.Assertions
	Reference ref.Reference
}

func (suite *PullInspectTestSuite) SetupSuite() {
	suite.Assertions = require.New(suite.T())
	address := testutil.SetupInMemoryRegistry(testutil.TestContext(suite.T()), suite.T(), 31888)
	suite.Reference = testutil.OCIReference(suite.T(), address, "", "", "")
}

func (suite *PullInspectTestSuite) Test_0_Pull() {
	suite.T().Log("E2E: Package Pull oci://")

	privateKeyFlag := "--signing-key=src/test/packages/zarf-test.prv-key"
	publicKeyFlag := "--key=src/test/packages/zarf-test.pub"

	outputPath := suite.T().TempDir()
	stdOut, stdErr, err := e2e.Zarf(suite.T(), "package", "create", "src/test/packages/11-simple-package", "-o", outputPath, privateKeyFlag, "--confirm")
	suite.NoError(err, stdOut, stdErr)

	out := filepath.Join(outputPath, fmt.Sprintf("zarf-package-simple-package-%s-0.0.1.tar.zst", e2e.Arch))
	ref := suite.Reference.String()
	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "publish", out, "oci://"+ref, "--plain-http", publicKeyFlag)
	suite.NoError(err, stdOut, stdErr)

	repository := ref + "/simple-package"
	unprefixedPackageRef := repository + ":0.0.1"
	simplePackageRef := "oci://" + unprefixedPackageRef
	// fail to pull the package without providing the public key
	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "pull", simplePackageRef, "--plain-http", "--verify=always")
	suite.Error(err, stdOut, stdErr)

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "pull", simplePackageRef, "--plain-http", publicKeyFlag, "-o", outputPath)
	suite.NoError(err, stdOut, stdErr)

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "pull", simplePackageRef, "--plain-http", "-o", outputPath)
	suite.NoError(err, stdOut, stdErr)

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "pull", unprefixedPackageRef, "--plain-http", "-o", outputPath)
	suite.NoError(err, stdOut, stdErr)

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "definition", unprefixedPackageRef, "--plain-http")
	suite.NoError(err, stdOut, stdErr)

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "definition", simplePackageRef, "--plain-http", "--verify=always")
	suite.Error(err, stdOut, stdErr)

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "sbom", simplePackageRef, "--plain-http", publicKeyFlag, "--output", suite.T().TempDir())
	suite.NoError(err, stdOut, stdErr)

	docsDir := suite.T().TempDir()
	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "documentation", simplePackageRef, "--plain-http", publicKeyFlag, "--output", docsDir)
	suite.NoError(err, stdOut, stdErr)
	suite.FileExists(filepath.Join(docsDir, "simple-package-documentation", "test.txt"))

	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{name: "missing tag", suffix: ":bad-tag"},
		{name: "missing digest", suffix: "@sha256:" + strings.Repeat("0", 64)},
	} {
		suite.Run(tc.name, func() {
			t := suite.T()
			reference := repository + tc.suffix
			source := "oci://" + reference
			_, stderr, err := e2e.Zarf(t, "package", "pull", source, "--plain-http", "-o", outputPath)
			require.Error(t, err, stderr)

			_, stderr, err = e2e.Zarf(t, "package", "inspect", "definition", source, "--plain-http")
			require.Error(t, err, stderr)
		})
	}

	// Verify inspect digest returns the same value from the local tarball and the OCI registry.
	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "digest", out)
	suite.NoError(err, stdOut, stdErr)
	tarballDigest := strings.TrimSpace(stdOut)
	suite.True(strings.HasPrefix(tarballDigest, "sha256:"))

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "digest", simplePackageRef, "--plain-http")
	suite.NoError(err, stdOut, stdErr)
	ociDigest := strings.TrimSpace(stdOut)
	suite.Equal(tarballDigest, ociDigest,
		"inspect digest should return the same value for the tarball and the OCI source it was published from")

	stdOut, stdErr, err = e2e.Zarf(suite.T(), "package", "inspect", "digest", unprefixedPackageRef, "--plain-http")
	suite.NoError(err, stdOut, stdErr)
	suite.Equal(ociDigest, strings.TrimSpace(stdOut))
}

func (suite *PullInspectTestSuite) Test_1_Init_Loads_OCI_Over_Plain_HTTP() {
	suite.T().Log("E2E: Init package load oci:// over plain HTTP")

	ref := fmt.Sprintf("oci://%s/simple-package:0.0.1", suite.Reference.String())
	_, stdErr, err := e2e.Zarf(suite.T(), "init", ref, "--plain-http")
	suite.Error(err, stdErr)
	suite.Contains(stdErr, `zarf init can only deploy packages of kind "ZarfInitConfig"`)
}

func (suite *PullInspectTestSuite) Test_2_Remote_Inspect() {
	suite.T().Log("E2E: Package Inspect oci://")

	// Test inspect on a public package.
	// NOTE: This also makes sure that Zarf does not attempt auth when inspecting a public package.
	ref := fmt.Sprintf("oci://ghcr.io/zarf-dev/packages/dos-games:1.0.0-%s", e2e.Arch)
	_, stdErr, err := e2e.Zarf(suite.T(), "package", "inspect", "definition", ref)
	suite.NoError(err, stdErr)
}

func TestPullInspectSuite(t *testing.T) {
	suite.Run(t, new(PullInspectTestSuite))
}

func TestPublishTransferLimits(t *testing.T) {
	ctx := testutil.TestContext(t)

	packageDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(packageDir, "data.bin"), testutil.RandomBytes(t, 2*1024*1024), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(packageDir, "zarf.yaml"), []byte(`kind: ZarfPackageConfig
metadata:
  name: large-package
  version: 0.0.1
components:
  - name: data
    required: true
    files:
      - source: data.bin
        target: data.bin
`), 0o600))
	outputPath := t.TempDir()
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", packageDir, "-o", outputPath, "--skip-sbom", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
	tarball := filepath.Join(outputPath, fmt.Sprintf("zarf-package-large-package-%s-0.0.1.tar.zst", e2e.Arch))
	stdOut, stdErr, err = e2e.Zarf(t, "package", "inspect", "digest", tarball)
	require.NoError(t, err, stdOut, stdErr)
	tarballDigest := strings.TrimSpace(stdOut)

	// Record blob upload PATCH sizes between Zarf and the registry.
	var mu sync.Mutex
	var patchSizes []int64
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: testutil.SetupInMemoryRegistryDynamic(ctx, t)})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/blobs/uploads/") {
			mu.Lock()
			patchSizes = append(patchSizes, r.ContentLength)
			mu.Unlock()
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	registry := strings.TrimPrefix(server.URL, "http://")

	t.Run("max chunk size uploads in chunks without changing the package", func(t *testing.T) {
		stdOut, stdErr, err := e2e.Zarf(t, "package", "publish", tarball, "oci://"+registry+"/chunked", "--plain-http", "--max-chunk-size=1")
		require.NoError(t, err, stdOut, stdErr)
		mu.Lock()
		require.NotEmpty(t, patchSizes, "expected the component archive to be uploaded in chunks")
		for _, size := range patchSizes {
			require.LessOrEqual(t, size, int64(1024*1024))
		}
		mu.Unlock()

		packageRef := fmt.Sprintf("oci://%s/chunked/large-package:0.0.1", registry)
		stdOut, stdErr, err = e2e.Zarf(t, "package", "inspect", "digest", packageRef, "--plain-http")
		require.NoError(t, err, stdOut, stdErr)
		require.Equal(t, tarballDigest, strings.TrimSpace(stdOut))
	})

	t.Run("max layer size splits the component archive and pulls back the same package", func(t *testing.T) {
		stdOut, stdErr, err := e2e.Zarf(t, "package", "publish", tarball, "oci://"+registry+"/split", "--plain-http", "--max-layer-size=1")
		require.NoError(t, err, stdOut, stdErr)

		packageRef := fmt.Sprintf("oci://%s/split/large-package:0.0.1", registry)
		remote, err := zoci.NewRemote(ctx, testutil.OCIReference(t, registry, "split/large-package", "0.0.1", ""), zoci.PlatformForArch(e2e.Arch),
			zoci.RemoteClientOptions{RemoteOptions: types.RemoteOptions{PlainHTTP: true}})
		require.NoError(t, err)
		root, err := remote.FetchRoot(ctx)
		require.NoError(t, err)
		files, err := layout.IndexPackageFiles(root)
		require.NoError(t, err)
		component, found := files.Find(layout.ComponentsDir + "/data.tar")
		require.True(t, found)
		require.True(t, component.Chunked())
		for _, chunk := range component.Layers {
			require.LessOrEqual(t, chunk.Size, int64(1024*1024))
		}

		pullPath := t.TempDir()
		stdOut, stdErr, err = e2e.Zarf(t, "package", "pull", packageRef, "--plain-http", "-o", pullPath)
		require.NoError(t, err, stdOut, stdErr)
		pulled := filepath.Join(pullPath, filepath.Base(tarball))
		stdOut, stdErr, err = e2e.Zarf(t, "package", "inspect", "digest", pulled)
		require.NoError(t, err, stdOut, stdErr)
		require.Equal(t, tarballDigest, strings.TrimSpace(stdOut), "the pulled package must match the original")
	})

	t.Run("max layer size is rejected for OCI sources", func(t *testing.T) {
		_, stdErr, err := e2e.Zarf(t, "package", "publish", fmt.Sprintf("oci://%s/chunked/large-package:0.0.1", registry), "oci://"+registry+"/copy", "--plain-http", "--max-layer-size=1")
		require.Error(t, err)
		require.Contains(t, stdErr, "--max-layer-size cannot be used when publishing from an OCI source")
	})
}
