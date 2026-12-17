// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestPackageSigning(t *testing.T) {
	t.Parallel()
	t.Log("E2E: Package Signing")

	t.Run("Create and verify a basic signed package", func(t *testing.T) {
		// set tmpdir and path to package
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		testPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch))

		// Create and sign the package in one operation.
		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", tmpdir, "--signing-key", filepath.Join("src", "test", "packages", "zarf-test.prv-key"))
		require.NoError(t, err, stdOut, stdErr)

		// Verify the package without an intermediate package sign operation.
		stdOut, stdErr, err = e2e.Zarf(t, "package", "verify", testPath, "--key", filepath.Join("src", "test", "packages", "zarf-test.pub"))
		require.NoError(t, err, stdOut, stdErr)
		require.Contains(t, stdErr, "verification complete")
		require.Contains(t, stdErr, "SUCCESS")
		require.Contains(t, stdErr, "checksum verification")
		require.Contains(t, stdErr, "signature verification")
		require.Contains(t, stdErr, "PASSED")
	})

	t.Run("Verify unsigned package", func(t *testing.T) {
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		testPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch))

		// create package without signing
		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", tmpdir)
		require.NoError(t, err, stdOut, stdErr)

		// verify unsigned package (should fail)
		stdOut, stdErr, err = e2e.Zarf(t, "package", "verify", testPath)
		require.Error(t, err, stdOut, stdErr)
		require.Contains(t, stdErr, "package is not signed - verification cannot be performed")
	})

	t.Run("Verify signed package without key fails", func(t *testing.T) {
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		testPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch))

		// create and sign package
		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", tmpdir)
		require.NoError(t, err, stdOut, stdErr)

		stdOut, stdErr, err = e2e.Zarf(t, "package", "sign", testPath, "--signing-key", filepath.Join("src", "test", "packages", "zarf-test.prv-key"))
		require.NoError(t, err, stdOut, stdErr)
		require.NotContains(t, stdErr, "package signature not verified; continuing")

		// try to verify without key (should fail)
		_, stdErr, err = e2e.Zarf(t, "package", "verify", testPath)
		require.Error(t, err)
		require.Contains(t, stdErr, "package was signed with a key; provide --key to verify")
	})

	t.Run("Loading a key-signed package with keyless identity fails by default", func(t *testing.T) {
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		testPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch))

		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", tmpdir, "--signing-key", filepath.Join("src", "test", "packages", "zarf-test.prv-key"))
		require.NoError(t, err, stdOut, stdErr)

		// Material for the wrong signing method must not be treated as "no material" under if-possible.
		_, stdErr, err = e2e.Zarf(t, "package", "inspect", "definition", testPath,
			"--certificate-identity", "signer@example.com", "--certificate-oidc-issuer", "https://accounts.google.com")
		require.Error(t, err)
		require.Contains(t, stdErr, "package was signed with a key but a keyless certificate identity was provided")
		require.NotContains(t, stdErr, "package signature not verified; continuing")
	})

	t.Run("Verify with key but unsigned package fails", func(t *testing.T) {
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		testPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch))

		// create package without signing
		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", tmpdir)
		require.NoError(t, err, stdOut, stdErr)

		// try to verify with key but package is not signed (should fail)
		_, stdErr, err = e2e.Zarf(t, "package", "verify", testPath, "--key", filepath.Join("src", "test", "packages", "zarf-test.pub"))
		require.Error(t, err)
		require.Contains(t, stdErr, "verification material was provided but the package is not signed")
	})

	t.Run("Partial verification inputs fail", func(t *testing.T) {
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		testPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch))

		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", tmpdir)
		require.NoError(t, err, stdOut, stdErr)

		// Each input signals intent to verify but cannot verify anything on its own.
		for _, args := range [][]string{
			{"--certificate-oidc-issuer", "https://accounts.google.com"},
			{"--key", ""},
			{"--trusted-root", filepath.Join(tmpdir, "trusted_root.json")},
		} {
			_, stdErr, err = e2e.Zarf(t, append([]string{"package", "inspect", "definition", testPath}, args...)...)
			require.Error(t, err, args)
			require.NotContains(t, stdErr, "package signature not verified; continuing", args)
		}

		// With no verification input, an unsigned package still loads with a warning.
		_, stdErr, err = e2e.Zarf(t, "package", "inspect", "definition", testPath)
		require.NoError(t, err, stdErr)
		require.Contains(t, stdErr, "package signature not verified; continuing")
	})

	t.Run("Signing an OCI package without its source prefix", func(t *testing.T) {
		registryURL := testutil.SetupInMemoryRegistryDynamic(testutil.TestContext(t), t)
		source := registryURL + "/implicit-sign-source/simple-package:0.0.1"

		// Create directly in the registry, then sign without the optional oci:// source prefix.
		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", filepath.Join("src", "test", "packages", "11-simple-package"), "-o", "oci://"+registryURL+"/implicit-sign-source", "--plain-http")
		require.NoError(t, err, stdOut, stdErr)

		stdOut, stdErr, err = e2e.Zarf(t, "package", "sign", source, "--signing-key", filepath.Join("src", "test", "packages", "zarf-test.prv-key"), "--plain-http")
		require.NoError(t, err, stdOut, stdErr)

		stdOut, stdErr, err = e2e.Zarf(t, "package", "verify", source, "--key", filepath.Join("src", "test", "packages", "zarf-test.pub"), "--plain-http")
		require.NoError(t, err, stdOut, stdErr)
	})

	t.Run("Re-signing honors the verify mode for the existing signature", func(t *testing.T) {
		tmpdir := t.TempDir()
		testCreate := filepath.Join("src", "test", "packages", "12-package-signing")
		pkgName := fmt.Sprintf("zarf-package-basic-signing-%s.tar.zst", e2e.Arch)
		signingKey, err := filepath.Abs(filepath.Join("src", "test", "packages", "zarf-test.prv-key"))
		require.NoError(t, err)
		publicKey, err := filepath.Abs(filepath.Join("src", "test", "packages", "zarf-test.pub"))
		require.NoError(t, err)
		wrongKey := writeUnrelatedPublicKey(t, tmpdir)

		unsignedDir := filepath.Join(tmpdir, "unsigned")
		stdOut, stdErr, err := e2e.Zarf(t, "package", "create", testCreate, "-o", unsignedDir)
		require.NoError(t, err, stdOut, stdErr)
		unsignedPath := filepath.Join(unsignedDir, pkgName)
		signedDir := filepath.Join(tmpdir, "signed")
		stdOut, stdErr, err = e2e.Zarf(t, "package", "create", testCreate, "-o", signedDir, "--signing-key", signingKey)
		require.NoError(t, err, stdOut, stdErr)
		signedPath := filepath.Join(signedDir, pkgName)

		resign := func(t *testing.T, src string, args ...string) (string, error) {
			t.Helper()
			args = append([]string{"package", "sign", src, "--signing-key", signingKey, "-o", t.TempDir()}, args...)
			_, stdErr, err := e2e.Zarf(t, args...)
			return stdErr, err
		}

		// Signed package: a mismatched key is fatal under the default if-possible mode.
		stdErr, err = resign(t, signedPath, "--overwrite", "--key", wrongKey)
		require.Error(t, err)
		require.Contains(t, stdErr, "existing package signature verification failed")

		stdErr, err = resign(t, signedPath, "--overwrite", "--certificate-identity", "signer@example.com", "--certificate-oidc-issuer", "https://accounts.google.com")
		require.Error(t, err)
		require.Contains(t, stdErr, "package was signed with a key but a keyless certificate identity was provided")

		stdErr, err = resign(t, signedPath, "--overwrite", "--key", wrongKey, "--verify=never")
		require.NoError(t, err, stdErr)

		stdErr, err = resign(t, signedPath, "--overwrite", "--key", publicKey, "--verify=always")
		require.NoError(t, err, stdErr)

		// Signed package without material: if-possible warns and continues, always fails.
		stdErr, err = resign(t, signedPath, "--overwrite")
		require.NoError(t, err, stdErr)
		require.Contains(t, stdErr, "existing package signature not verified before re-signing")

		stdErr, err = resign(t, signedPath, "--overwrite", "--verify=always")
		require.Error(t, err)
		require.Contains(t, stdErr, "provide --key to verify")

		// Unsigned package: material or always mode expects a signature that is not there.
		stdErr, err = resign(t, unsignedPath, "--key", publicKey)
		require.Error(t, err)
		require.Contains(t, stdErr, "verification material was provided but the package is not signed")

		stdErr, err = resign(t, unsignedPath, "--verify=always")
		require.Error(t, err)
		require.Contains(t, stdErr, "package is not signed")

		// package.verify from the config file applies to sign.
		configDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(configDir, "zarf-config.yaml"), []byte("package:\n  verify: always\n"), 0o600))
		absSignedPath, err := filepath.Abs(signedPath)
		require.NoError(t, err)
		_, stdErr, err = e2e.ZarfInDir(t, configDir, "package", "sign", absSignedPath, "--signing-key", signingKey, "-o", t.TempDir(), "--overwrite")
		require.Error(t, err)
		require.Contains(t, stdErr, "provide --key to verify")
	})
}

// writeUnrelatedPublicKey writes a freshly generated ECDSA public key that does not match any test signing key.
func writeUnrelatedPublicKey(t *testing.T, dir string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	path := filepath.Join(dir, "unrelated.pub")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))
	return path
}
