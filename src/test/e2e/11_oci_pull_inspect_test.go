// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package test provides e2e tests for Zarf.
package test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/test/testutil"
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
