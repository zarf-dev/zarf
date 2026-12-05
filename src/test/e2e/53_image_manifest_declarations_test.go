// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory" // used for docker test registry
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

// TestImageManifestDeclarations creates a v1beta1 package whose images resolve through multi-platform
// indexes, one of them pinned to a manifest digest the tag does not point at, and checks build.images.
func TestImageManifestDeclarations(t *testing.T) {
	t.Log("E2E: image manifest declarations and build.images")
	ctx := testutil.TestContext(t)
	registryURL := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	pushIndex := func(repo *remote.Repository, tag string) map[string]ocispec.Descriptor {
		t.Helper()
		children := map[string]ocispec.Descriptor{}
		var descs []ocispec.Descriptor
		for _, arch := range []string{"amd64", "arm64"} {
			desc := testutil.PushSinglePlatformImage(ctx, t, repo, arch)
			desc.Platform = &ocispec.Platform{OS: "linux", Architecture: arch}
			children[arch] = desc
			descs = append(descs, desc)
		}
		idx := testutil.PushIndex(ctx, t, repo, descs)
		require.NoError(t, repo.Tag(ctx, idx, tag))
		return children
	}
	appRepo := testutil.NewRepo(t, registryURL+"/app")
	appChildren := pushIndex(appRepo, "1.0")
	pinnedRepo := testutil.NewRepo(t, registryURL+"/pinned")
	pinnedChildren := pushIndex(pinnedRepo, "1.0")
	pinnedAMD64 := testutil.PushSinglePlatformImage(ctx, t, pinnedRepo, "amd64")
	wrongPlatform := testutil.PushSinglePlatformImage(ctx, t, pinnedRepo, "arm64")
	require.NotEqual(t, pinnedChildren["amd64"].Digest, pinnedAMD64.Digest)

	appRef := registryURL + "/app:1.0"
	pinnedRef := registryURL + "/pinned:1.0"
	writeDefinition := func(pin string) string {
		t.Helper()
		dir := t.TempDir()
		definition := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: image-manifests
components:
  - name: tagged
    images:
      - name: %s
  - name: pinned
    images:
      - name: %s
        manifests:
          - platform:
              os: linux
              architecture: amd64
            digest: %s
          - platform:
              os: linux
              architecture: arm64
`, appRef, pinnedRef, pin)
		require.NoError(t, os.WriteFile(filepath.Join(dir, layout.ZarfYAML), []byte(definition), 0o600))
		return dir
	}

	output := t.TempDir()
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", writeDefinition(pinnedAMD64.Digest.String()), "-o", output, "--architecture", "amd64", "--skip-sbom", "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	pkgLayout, err := layout.LoadFromTar(t.Context(), filepath.Join(output, "zarf-package-image-manifests-amd64.tar.zst"), layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
	amd64 := api.ImagePlatform{OS: "linux", Architecture: "amd64"}
	require.Equal(t, []api.ImageObservation{
		{Component: "tagged", Reference: appRef, Platform: amd64, Digest: appChildren["amd64"].Digest.String()},
		{Component: "pinned", Reference: pinnedRef, Platform: amd64, Digest: pinnedAMD64.Digest.String()},
	}, pkgLayout.Definition().Build.Images)

	_, stdErr, err = e2e.Zarf(t, "package", "create", writeDefinition(wrongPlatform.Digest.String()), "-o", t.TempDir(), "--architecture", "amd64", "--skip-sbom", "--confirm")
	require.Error(t, err)
	require.Contains(t, stdErr, "has platform linux/arm64, declared linux/amd64")
}
