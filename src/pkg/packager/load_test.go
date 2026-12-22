// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestLoadPackagePartialChecksUnpulledLayers(t *testing.T) {
	ctx := testutil.TestContext(t)
	pkg, err := layout.LoadFromTar(ctx, filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"), layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })
	signOpts := signing.DefaultSignBlobOptions()
	signOpts.Key = filepath.Join("testdata", "publish", "cosign.key")
	signOpts.Password = "password"
	require.NoError(t, pkg.SignPackage(ctx, &signOpts))

	arch := pkg.Definition().Build.Architecture
	remoteOpts := defaultTestRemoteOptions()
	published, err := PublishPackageToRegistry(ctx, pkg, createRegistry(ctx, t), PublishPackageOptions{RemoteOptions: remoteOpts})
	require.NoError(t, err)
	source, err := zoci.NewRemote(ctx, published.Reference, zoci.PlatformForArch(arch), zoci.RemoteClientOptions{RemoteOptions: remoteOpts})
	require.NoError(t, err)
	original, root, err := source.FetchRootSnapshot(ctx)
	require.NoError(t, err)

	verifyOpts := signing.DefaultVerifyBlobOptions()
	verifyOpts.Key = filepath.Join("testdata", "publish", "cosign.pub")
	loadOpts := LoadOptions{
		Architecture:         arch,
		CachePath:            t.TempDir(),
		LayerSelection:       &zoci.LayerSelection{},
		RemoteOptions:        remoteOpts,
		VerificationStrategy: layout.VerifyAlways,
		VerifyBlobOptions:    &verifyOpts,
	}
	const componentPath = "components/test.tar"
	partial, err := LoadPackage(ctx, published.Reference.String(), loadOpts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, partial.Cleanup()) })
	require.NoFileExists(t, filepath.Join(partial.DirPath(), filepath.FromSlash(componentPath)))
	require.Equal(t, original.Digest, partial.Digest())

	componentIndex := slices.IndexFunc(root.Layers, func(layer ocispec.Descriptor) bool {
		return layer.Annotations[ocispec.AnnotationTitle] == componentPath
	})
	require.NotEqual(t, -1, componentIndex)
	for _, tc := range []struct {
		name    string
		replace bool
		wantErr string
	}{
		{name: "missing", wantErr: `"components/test.tar" from checksums.txt is missing`},
		{name: "mismatched", replace: true, wantErr: `digest for "components/test.tar" does not match checksums.txt`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modified := *root
			modified.Layers = slices.Clone(root.Layers)
			if tc.replace {
				data := []byte("replacement component contents")
				replacement := content.NewDescriptorFromBytes(modified.Layers[componentIndex].MediaType, data)
				replacement.Annotations = map[string]string{ocispec.AnnotationTitle: componentPath}
				require.NoError(t, source.Repo().Blobs().Push(ctx, replacement, bytes.NewReader(data)))
				modified.Layers[componentIndex] = replacement
			} else {
				modified.Layers = slices.Delete(modified.Layers, componentIndex, componentIndex+1)
			}
			data, err := json.Marshal(modified)
			require.NoError(t, err)
			manifest := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, data)
			require.NoError(t, source.Repo().Manifests().PushReference(ctx, manifest, bytes.NewReader(data), tc.name))
			changed := testutil.OCIReference(t, published.Reference.Registry(), published.Reference.Repository(), tc.name, "")
			_, err = LoadPackage(ctx, changed.String(), loadOpts)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestOCIOperationsArchitecturePrecedence(t *testing.T) {
	target := "arm64"
	if runtime.GOARCH == target {
		target = "amd64"
	}
	ctx := testutil.TestContext(t)
	reg := createRegistry(ctx, t)
	source := t.TempDir()
	definition := `kind: ZarfPackageConfig
metadata:
  name: architecture
  version: 0.0.1
components:
  - name: empty
`
	require.NoError(t, os.WriteFile(filepath.Join(source, layout.ZarfYAML), []byte(definition), 0o600))
	var sourceRef string
	for _, arch := range []string{"amd64", "arm64"} {
		var err error
		sourceRef, err = Create(ctx, source, "oci://"+reg.String(), CreateOptions{Architecture: arch, CachePath: t.TempDir(), SkipSBOM: true, RemoteOptions: defaultTestRemoteOptions()})
		require.NoError(t, err)
	}
	for _, tt := range []struct{ name, option, want string }{
		{"explicit overrides host", target, target},
		{"empty uses host", "", runtime.GOARCH},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("load", func(t *testing.T) {
				pkgLayout, err := LoadPackage(ctx, "oci://"+sourceRef, LoadOptions{Architecture: tt.option, CachePath: t.TempDir(), RemoteOptions: defaultTestRemoteOptions()})
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
				require.Equal(t, tt.want, pkgLayout.Definition().Metadata.Architecture)
			})
			t.Run("pull", func(t *testing.T) {
				archive, err := Pull(ctx, "oci://"+sourceRef, t.TempDir(), PullOptions{Architecture: tt.option, CachePath: t.TempDir(), RemoteOptions: defaultTestRemoteOptions()})
				require.NoError(t, err)
				pulled, err := layout.LoadFromTar(ctx, archive, layout.PackageLayoutOptions{})
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, pulled.Cleanup()) })
				require.Equal(t, tt.want, pulled.Definition().Metadata.Architecture)
			})
			t.Run("digest", func(t *testing.T) {
				// Obtain a verified baseline without depending on the pull subtest.
				archive, err := Pull(ctx, "oci://"+sourceRef, t.TempDir(), PullOptions{Architecture: tt.want, CachePath: t.TempDir(), RemoteOptions: defaultTestRemoteOptions()})
				require.NoError(t, err)
				baseline, err := layout.LoadFromTar(ctx, archive, layout.PackageLayoutOptions{})
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, baseline.Cleanup()) })
				require.Equal(t, tt.want, baseline.Definition().Metadata.Architecture)
				wantDigest, err := PackageDigest(ctx, archive, PackageDigestOptions{})
				require.NoError(t, err)
				digest, err := PackageDigest(ctx, "oci://"+sourceRef, PackageDigestOptions{Architecture: tt.option, RemoteOptions: defaultTestRemoteOptions()})
				require.NoError(t, err)
				require.Equal(t, wantDigest, digest)
			})
			t.Run("copy", func(t *testing.T) {
				src, err := ref.Parse(sourceRef)
				require.NoError(t, err)
				dst := testutil.OCIReference(t, src.Registry(), src.Repository(), "copy-"+tt.want, "")
				require.NoError(t, CopyPackageToRegistry(ctx, src, dst, PublishFromOCIOptions{Architecture: tt.option, RemoteOptions: defaultTestRemoteOptions()}))
				copied, err := LoadPackage(ctx, "oci://"+dst.String(), LoadOptions{Architecture: tt.want, CachePath: t.TempDir(), RemoteOptions: defaultTestRemoteOptions()})
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, copied.Cleanup()) })
				require.Equal(t, tt.want, copied.Definition().Metadata.Architecture)
				other := target
				if tt.want == target {
					other = runtime.GOARCH
				}
				_, err = LoadPackage(ctx, "oci://"+dst.String(), LoadOptions{Architecture: other, CachePath: t.TempDir(), RemoteOptions: defaultTestRemoteOptions()})
				require.Error(t, err, "copy must select one platform rather than the entire index")
			})
		})
	}
}

func TestLoadPackage(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	tests := []struct {
		name   string
		source string
		shasum string
	}{
		{
			name:   "tarball",
			source: filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"),
			shasum: "f9b15b1bc0f760a87bad68196b339a8ce8330e3a0241191a826a8962a88061f1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, shasum := range []string{tt.shasum, ""} {
				opt := LoadOptions{
					Shasum: shasum,
					Filter: filters.Empty(),
				}
				pkgLayout, err := LoadPackage(ctx, tt.source, opt)
				require.NoError(t, err)

				require.Equal(t, "test", pkgLayout.Definition().Metadata.Name)
				require.Equal(t, "0.0.1", pkgLayout.Definition().Metadata.Version)
				require.Len(t, pkgLayout.Definition().Components, 1)
			}

			opt := LoadOptions{
				Shasum: strings.Repeat("0", len(tt.shasum)),
				Filter: filters.Empty(),
			}
			_, err := LoadPackage(ctx, tt.source, opt)
			require.ErrorContains(t, err, fmt.Sprintf("to be %s, found %s", opt.Shasum, tt.shasum))
		})
	}

	t.Run("VerificationStrategy explicit values", func(t *testing.T) {
		t.Parallel()

		tarPath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")

		keyPath := filepath.Join("layout", "testdata", "cosign.pub")
		verifyOpts := signing.DefaultVerifyBlobOptions()
		verifyOpts.Key = keyPath

		// VerifyNever should skip verification entirely and succeed
		opt := LoadOptions{
			VerificationStrategy: layout.VerifyNever,
			VerifyBlobOptions:    &verifyOpts,
			Filter:               filters.Empty(),
		}
		pkgLayout, err := LoadPackage(ctx, tarPath, opt)
		require.NoError(t, err)
		require.Equal(t, "test", pkgLayout.Definition().Metadata.Name)

		// VerifyIfPossible with no material should warn but continue on unsigned package
		opt = LoadOptions{
			VerificationStrategy: layout.VerifyIfPossible,
			Filter:               filters.Empty(),
		}
		pkgLayout, err = LoadPackage(ctx, tarPath, opt)
		require.NoError(t, err)
		require.Equal(t, "test", pkgLayout.Definition().Metadata.Name)

		// VerifyIfPossible with a key against an unsigned package is always fatal
		opt = LoadOptions{
			VerificationStrategy: layout.VerifyIfPossible,
			VerifyBlobOptions:    &verifyOpts,
			Filter:               filters.Empty(),
		}
		_, err = LoadPackage(ctx, tarPath, opt)
		require.Error(t, err)
		require.Contains(t, err.Error(), "signature verification failed")

		// VerifyAlways should fail on unsigned package
		opt = LoadOptions{
			VerificationStrategy: layout.VerifyAlways,
			VerifyBlobOptions:    &verifyOpts,
			Filter:               filters.Empty(),
		}
		_, err = LoadPackage(ctx, tarPath, opt)
		require.Error(t, err)
		require.Contains(t, err.Error(), "signature verification failed")
	})
}
func TestLoadPackageAppliesFilter(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	tarPath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkgLayout, err := LoadPackage(ctx, tarPath, LoadOptions{Filter: filters.BySelectState("not-present")})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
	require.Empty(t, pkgLayout.Definition().Components)
}

func TestLoadSplitPackage(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	tests := []struct {
		name        string
		packagePath string
		packageName string
	}{
		{
			name:        "split file output",
			packagePath: filepath.Join("testdata", "load-package", "split"),
			packageName: "split",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpdir := t.TempDir()

			// Generate random binary file, this ensures that the decompressed package will be >1mb and can be split
			f, err := os.Create(filepath.Join(tt.packagePath, "random_1mb.bin"))
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, f.Close())
				require.NoError(t, os.RemoveAll(f.Name()))
			})
			var mb int64 = 1024 * 1024
			_, err = io.CopyN(f, rand.Reader, mb)
			require.NoError(t, err)

			// Create the split package
			packageSource, err := Create(ctx, tt.packagePath, tmpdir, CreateOptions{
				MaxPackageSizeMB: 1,
				SkipSBOM:         true,
			})
			require.NoError(t, err)

			// Load the split package, verify that the split package became one
			opt := LoadOptions{
				Filter: filters.Empty(),
			}
			_, err = LoadPackage(ctx, packageSource, opt)
			require.NoError(t, err)
			assembledName := fmt.Sprintf("zarf-package-%s-amd64.tar.zst", tt.packageName)
			require.FileExists(t, filepath.Join(tmpdir, assembledName))
		})
	}
}

func TestIdentifySource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		src             string
		expectedSrcType string
	}{
		{
			name:            "oci",
			src:             "oci://ghcr.io/defenseunicorns/packages/init:1.0.0",
			expectedSrcType: "oci",
		},
		{
			name:            "https",
			src:             "https://github.com/zarf-dev/zarf/releases/download/v1.0.0/zarf-init-amd64-v1.0.0.tar.zst",
			expectedSrcType: "https",
		},
		{
			name:            "http",
			src:             "http://github.com/zarf-dev/zarf/releases/download/v1.0.0/zarf-init-amd64-v1.0.0.tar.zst",
			expectedSrcType: "http",
		},
		{
			name:            "local tar init zst",
			src:             "zarf-init-amd64-v1.0.0.tar.zst",
			expectedSrcType: "tarball",
		},
		{
			name:            "local tar",
			src:             "zarf-package-manifests-amd64-v1.0.0.tar",
			expectedSrcType: "tarball",
		},
		{
			name:            "local tar manifest zst",
			src:             "zarf-package-manifests-amd64-v1.0.0.tar.zst",
			expectedSrcType: "tarball",
		},
		{
			name:            "local tar split",
			src:             "testdata/.part000",
			expectedSrcType: "split",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srcType, err := identifySource(tt.src)
			require.NoError(t, err)
			require.Equal(t, tt.expectedSrcType, srcType)
		})
	}
}

func TestPackageFromSourceOrCluster(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	_, err := GetPackageFromSourceOrCluster(ctx, nil, "test", "", LoadOptions{})
	require.EqualError(t, err, "cannot get Zarf package from Kubernetes without configuration")

	pkgPath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkg, err := GetPackageFromSourceOrCluster(ctx, nil, pkgPath, "", LoadOptions{})
	require.NoError(t, err)
	require.Equal(t, "test", pkg.Metadata.Name)

	c := &cluster.Cluster{
		Clientset: fake.NewClientset(),
	}
	betaPkg := convert.PackageFromV1beta1(v1beta1.Package{
		APIVersion: v1beta1.APIVersion,
		Metadata:   v1beta1.PackageMetadata{Name: "beta-test"},
	})
	_, err = c.RecordPackageDeployment(ctx, betaPkg, digest.FromString("abcdeadbeef"), nil, 1)
	require.NoError(t, err)
	pkg, err = GetPackageFromSourceOrCluster(ctx, c, "beta-test", "", LoadOptions{})
	require.NoError(t, err)
	require.Equal(t, v1beta1.APIVersion, pkg.APIVersion)
	require.Equal(t, "beta-test", pkg.Metadata.Name)
}

func TestLoadPackageCarriesDeploymentSelection(t *testing.T) {
	t.Parallel()

	for _, transport := range []string{"tar", "oci"} {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			sourceDir := t.TempDir()
			targetDir := t.TempDir()
			one := filepath.Join(targetDir, "one")
			two := filepath.Join(targetDir, "two")
			require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "one.txt"), []byte("selected"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "two.txt"), []byte("excluded"), 0o600))
			definition := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: selection-provenance
  version: 1.0.0
components:
  - name: one
    optional: true
    files:
      - source: one.txt
        destination: %q
  - name: two
    optional: true
    files:
      - source: two.txt
        destination: %q
`, one, two)
			require.NoError(t, os.WriteFile(filepath.Join(sourceDir, layout.ZarfYAML), []byte(definition), 0o600))
			output := t.TempDir()
			if transport == "oci" {
				output = "oci://" + createRegistry(ctx, t).String()
			}
			source, err := Create(ctx, sourceDir, output, CreateOptions{
				SkipSBOM:      true,
				CachePath:     t.TempDir(),
				RemoteOptions: defaultTestRemoteOptions(),
			})
			require.NoError(t, err)
			pkgLayout, err := LoadPackage(ctx, source, LoadOptions{
				Filter:        filters.Combine(filters.Empty(), filters.ForDeploy(" , ONE, -TWO, ")),
				CachePath:     t.TempDir(),
				RemoteOptions: defaultTestRemoteOptions(),
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
			selectors, applied := pkgLayout.Definition().ComponentSelectors()
			require.True(t, applied)
			require.Equal(t, []string{"one", "-two"}, selectors)

			result, err := Deploy(ctx, pkgLayout, DeployOptions{})
			require.NoError(t, err)
			require.Equal(t, "one", result.DeployedComponents[0].Name)
			content, err := os.ReadFile(one)
			require.NoError(t, err)
			require.Equal(t, "selected", string(content))
			require.NoFileExists(t, two)
		})
	}
}
