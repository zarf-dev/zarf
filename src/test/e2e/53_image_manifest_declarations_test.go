// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory" // used for docker test registry
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

// TestImageManifestDeclarations creates a v1beta1 package whose images resolve through multi-platform indexes,
// one of them pinned to a manifest the tag's index lists but platform resolution would not select, and one
// selected by a declared platform variant, and checks the packaged manifests and declaration failures.
func TestImageManifestDeclarations(t *testing.T) {
	t.Log("E2E: image manifest declarations")
	ctx := testutil.TestContext(t)
	registryURL := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	pushIndex := func(repo *remote.Repository, tag string, archs ...string) []ocispec.Descriptor {
		t.Helper()
		var children []ocispec.Descriptor
		for _, arch := range archs {
			desc := testutil.PushSinglePlatformImage(ctx, t, repo, arch)
			desc.Platform = &ocispec.Platform{OS: "linux", Architecture: arch}
			children = append(children, desc)
		}
		idx := testutil.PushIndex(ctx, t, repo, children)
		require.NoError(t, repo.Tag(ctx, idx, tag))
		return children
	}
	appChildren := pushIndex(testutil.NewRepo(t, registryURL+"/app"), "1.0", "amd64", "arm64")
	// Platform resolution selects the first linux/amd64 manifest; the pin selects the second.
	pinnedRepo := testutil.NewRepo(t, registryURL+"/pinned")
	pinnedChildren := pushIndex(pinnedRepo, "1.0", "amd64", "amd64", "arm64")
	pinnedAMD64, pinnedARM64 := pinnedChildren[1], pinnedChildren[2]
	untagged := testutil.PushSinglePlatformImage(ctx, t, pinnedRepo, "amd64")
	// Platform resolution selects the first linux/amd64 manifest (v3); a linux/amd64/v1 declaration selects the second.
	variantsRepo := testutil.NewRepo(t, registryURL+"/variants")
	variantV3 := testutil.PushSinglePlatformImage(ctx, t, variantsRepo, "amd64")
	variantV3.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64", Variant: "v3"}
	variantV1 := testutil.PushSinglePlatformImage(ctx, t, variantsRepo, "amd64")
	variantV1.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	require.NoError(t, variantsRepo.Tag(ctx, testutil.PushIndex(ctx, t, variantsRepo, []ocispec.Descriptor{variantV3, variantV1}), "1.0"))

	appRef := registryURL + "/app:1.0"
	pinnedRef := registryURL + "/pinned:1.0"
	variantsRef := registryURL + "/variants:1.0"
	writeDefinition := func(pin, variantPlatform string) string {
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
          - platform: linux/amd64
            digest: %s
          - platform: linux/arm64
  - name: variants
    images:
      - name: %s
        manifests:
          - platform: %s
`, appRef, pinnedRef, pin, variantsRef, variantPlatform)
		require.NoError(t, os.WriteFile(filepath.Join(dir, layout.ZarfYAML), []byte(definition), 0o600))
		return dir
	}

	output := t.TempDir()
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", writeDefinition(pinnedAMD64.Digest.String(), "linux/amd64/v1"), "-o", output, "--architecture", "amd64", "--skip-sbom", "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	pkgLayout, err := layout.LoadFromTar(t.Context(), filepath.Join(output, "zarf-package-image-manifests-amd64.tar.zst"), layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
	idxBytes, err := os.ReadFile(filepath.Join(pkgLayout.GetImageDirPath(), "index.json"))
	require.NoError(t, err)
	var idx ocispec.Index
	require.NoError(t, json.Unmarshal(idxBytes, &idx))
	packaged := map[string]string{}
	for _, desc := range idx.Manifests {
		packaged[desc.Annotations[ocispec.AnnotationRefName]] = desc.Digest.String()
	}
	require.Equal(t, map[string]string{
		appRef:      appChildren[0].Digest.String(),
		pinnedRef:   pinnedAMD64.Digest.String(),
		variantsRef: variantV1.Digest.String(),
	}, packaged)

	for _, tc := range []struct {
		name            string
		pin             string
		variantPlatform string
		wantErr         string
	}{
		{name: "pin for another platform", pin: pinnedARM64.Digest.String(), variantPlatform: "linux/amd64/v1", wantErr: "has platform linux/arm64, declared linux/amd64"},
		{name: "pin not referenced by tag", pin: untagged.Digest.String(), variantPlatform: "linux/amd64/v1", wantErr: "does not reference pinned manifest " + untagged.Digest.String()},
		{name: "ambiguous platform", pin: pinnedAMD64.Digest.String(), variantPlatform: "linux/amd64", wantErr: "set a variant or manifest digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdErr, err := e2e.Zarf(t, "package", "create", writeDefinition(tc.pin, tc.variantPlatform), "-o", t.TempDir(), "--architecture", "amd64", "--skip-sbom", "--confirm")
			require.Error(t, err)
			require.Contains(t, stdErr, tc.wantErr)
		})
	}
}
