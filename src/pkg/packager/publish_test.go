// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	goyaml "github.com/goccy/go-yaml"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote/errcode"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
	legacyerrdef "oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
)

func defaultTestRemoteOptions() types.RemoteOptions {
	return types.RemoteOptions{
		PlainHTTP: true,
	}
}

func pullFromRemote(ctx context.Context, t *testing.T, packageRef string, architecture string, publicKeyPath string, cachePath string, remoteOptions types.RemoteOptions) *layout.PackageLayout {
	t.Helper()

	verifyOpts := signing.DefaultVerifyBlobOptions()
	verifyOpts.Key = publicKeyPath

	// Generate tmpdir and pull published package from local registry
	pullOCIOpts := pullOCIOptions{
		Source:            packageRef,
		Architecture:      architecture,
		Filter:            filters.Empty(),
		VerifyBlobOptions: &verifyOpts,
		RemoteClientOptions: zoci.RemoteClientOptions{
			CachePath:     cachePath,
			RemoteOptions: remoteOptions,
		},
	}
	pkgLayout, err := pullOCI(ctx, pullOCIOpts)
	require.NoError(t, err)

	return pkgLayout
}

func createRegistry(ctx context.Context, t *testing.T) ref.Namespace {
	return testutil.OCINamespace(t, testutil.SetupInMemoryRegistryDynamic(ctx, t), "my-namespace")
}

func TestPublishError(t *testing.T) {
	ctx := context.Background()

	registryURL := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	defaultRef := testutil.OCINamespace(t, registryURL, "my-namespace")

	tt := []struct {
		name          string
		packageLayout *layout.PackageLayout
		ref           ref.Namespace
		opts          PublishPackageOptions
		expectErr     error
	}{
		{
			name:      "Test empty publish opts",
			opts:      PublishPackageOptions{},
			expectErr: errors.New("invalid registry"),
		},
		{
			name:          "Test empty path",
			packageLayout: nil,
			ref:           defaultRef,
			opts:          PublishPackageOptions{},
			expectErr:     errors.New("package layout must be specified"),
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PublishPackageToRegistry(context.Background(), tc.packageLayout, tc.ref, tc.opts)
			require.ErrorContains(t, err, tc.expectErr.Error())
		})
	}
}

func TestLegacyPublishRejectsArtifactDestination(t *testing.T) {
	destination := registry.Reference{Registry: "registry.example.com", Repository: "team", Reference: "release"}
	_, err := PublishPackage(t.Context(), nil, destination, PublishPackageOptions{})
	require.ErrorIs(t, err, legacyerrdef.ErrInvalidReference)

	_, err = PublishSkeleton(t.Context(), "", destination, PublishSkeletonOptions{})
	require.ErrorIs(t, err, legacyerrdef.ErrInvalidReference)
}

func TestCopyPackageToRegistryValidation(t *testing.T) {
	valid := testutil.OCIReference(t, "example.com", "package", "", "")
	for _, tc := range []struct {
		name string
		src  ref.Reference
		dst  ref.Reference
		want string
	}{
		{name: "invalid source", dst: valid, want: "failed to validate source registry"},
		{name: "invalid destination", src: valid, want: "failed to validate destination registry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CopyPackageToRegistry(t.Context(), tc.src, tc.dst, PublishFromOCIOptions{})
			require.ErrorIs(t, err, errdef.ErrInvalidReference)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("mismatched repository names", func(t *testing.T) {
		dst := testutil.OCIReference(t, "example.com", "other-package", "", "")
		err := CopyPackageToRegistry(t.Context(), valid, dst, PublishFromOCIOptions{})
		require.ErrorContains(t, err, "source and destination repositories must have the same name")
	})
}

func TestCopyPackageToRegistryVerifiesSource(t *testing.T) {
	ctx := testutil.TestContext(t)
	remoteOptions := defaultTestRemoteOptions()
	packagePath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkg, err := layout.LoadFromTar(ctx, packagePath, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })

	source := createRegistry(ctx, t)
	publishOpts := PublishPackageOptions{RemoteOptions: remoteOptions}
	published, err := PublishPackageToRegistry(ctx, pkg, source, publishOpts)
	require.NoError(t, err)
	dst := testutil.OCIReference(t, createRegistry(ctx, t).Registry(), published.Reference.Repository(), "copied", "")
	verifyOpts := signing.DefaultVerifyBlobOptions()
	verifyOpts.Key = filepath.Join("testdata", "publish", "cosign.pub")
	copyOpts := PublishFromOCIOptions{
		Architecture:  pkg.Definition().Build.Architecture,
		RemoteOptions: remoteOptions,
		Verification: &CopyPackageVerificationOptions{
			Strategy:          layout.VerifyAlways,
			VerifyBlobOptions: &verifyOpts,
			CachePath:         t.TempDir(),
		},
	}

	err = CopyPackageToRegistry(ctx, published.Reference, dst, copyOpts)
	require.ErrorContains(t, err, "package is not signed")
	destination := testutil.NewRepo(t, dst.Registry()+"/"+dst.Repository())
	_, err = destination.Resolve(ctx, dst.Tag())
	require.ErrorIs(t, err, errdef.ErrNotFound)

	signOpts := signing.DefaultSignBlobOptions()
	signOpts.Key = filepath.Join("testdata", "publish", "cosign.key")
	signOpts.Password = "password"
	require.NoError(t, pkg.SignPackage(ctx, &signOpts))
	published, err = PublishPackageToRegistry(ctx, pkg, source, publishOpts)
	require.NoError(t, err)
	require.NoError(t, CopyPackageToRegistry(ctx, published.Reference, dst, copyOpts))

	copied, err := LoadPackage(ctx, dst.String(), LoadOptions{
		Architecture:         copyOpts.Architecture,
		CachePath:            copyOpts.Verification.CachePath,
		RemoteOptions:        remoteOptions,
		VerificationStrategy: layout.VerifyAlways,
		VerifyBlobOptions:    &verifyOpts,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, copied.Cleanup()) })
	require.Equal(t, pkg.Digest(), copied.Digest())
}

func TestPublishSkeleton(t *testing.T) {
	tt := []struct {
		name        string
		path        string
		opts        PublishSkeletonOptions
		expectedTag string
	}{
		{
			name: "Publish skeleton package",
			path: "testdata/skeleton",
			opts: PublishSkeletonOptions{
				RemoteOptions: defaultTestRemoteOptions(),
			},
			expectedTag: "0.0.1",
		},
		{
			name: "Publish skeleton package with tag",
			path: "testdata/skeleton",
			opts: PublishSkeletonOptions{
				RemoteOptions: defaultTestRemoteOptions(),
				Tag:           "latest",
			},
			expectedTag: "latest",
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			registryRef := createRegistry(ctx, t)

			// Publish test package
			ref, err := PublishSkeletonToRegistry(ctx, tc.path, registryRef, tc.opts)
			require.NoError(t, err)
			require.Equal(t, tc.expectedTag, ref.Tag())

			// Read and unmarshall expected
			data, err := os.ReadFile(filepath.Join(tc.path, layout.ZarfYAML))
			require.NoError(t, err)
			var expectedPkg v1alpha1.ZarfPackage
			err = goyaml.Unmarshal(data, &expectedPkg)
			require.NoError(t, err)
			expectedPkg = convert.PackageToV1alpha1(convert.PackageFromV1alpha1(expectedPkg))

			rmt, err := zoci.NewRemote(ctx, ref, zoci.PlatformForArch(v1alpha1.SkeletonArch), zoci.RemoteClientOptions{
				RemoteOptions: types.RemoteOptions{PlainHTTP: true},
			})
			require.NoError(t, err)

			// Fetch from remote and compare
			pkg, err := rmt.FetchPackageDefinition(ctx)
			require.NoError(t, err)

			// HACK(mkcp): Match necessary fields to establish equality
			pkg.Build = api.BuildData{}
			pkg.Build.AggregateChecksum = ""
			expected := convert.PackageFromV1alpha1(expectedPkg)
			expected.Build = api.BuildData{}
			expected.Metadata.Architecture = "skeleton"

			// NOTE(mkcp): In future schema version move ZarfPackage.Metadata.AggregateChecksum
			// to ZarfPackage.Build.AggregateChecksum. See ADR #26
			require.Equal(t, expected, pkg)
		})
	}
}

func TestPublishSkeletonLegacyReference(t *testing.T) {
	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)

	published, err := PublishSkeleton(ctx, "testdata/skeleton", registry.Reference{
		Registry:  address,
		Reference: "ignored",
	}, PublishSkeletonOptions{
		RemoteOptions: defaultTestRemoteOptions(),
		Tag:           "legacy",
	})
	require.NoError(t, err)

	ref, err := ref.Parse(published.String())
	require.NoError(t, err)
	require.Equal(t, "simple-package", ref.Repository())
	require.Equal(t, "legacy", ref.Tag())
	remote, err := zoci.NewRemote(ctx, ref, zoci.PlatformForArch(v1alpha1.SkeletonArch), zoci.RemoteClientOptions{
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)
	pkg, err := remote.FetchPackageDefinition(ctx)
	require.NoError(t, err)
	require.Equal(t, v1alpha1.SkeletonArch, pkg.Metadata.Architecture)
}

func TestPublishPackage(t *testing.T) {
	tt := []struct {
		name        string
		path        string
		opts        PublishPackageOptions
		expectedTag string
	}{
		{
			name: "Publish package",
			path: filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"),
			opts: PublishPackageOptions{
				RemoteOptions: defaultTestRemoteOptions(),
			},
			expectedTag: "0.0.1",
		},
		{
			name: "Publish package with specified tag different from version",
			path: filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"),
			opts: PublishPackageOptions{
				RemoteOptions: defaultTestRemoteOptions(),
				Tag:           "latest",
			},
			expectedTag: "latest",
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			registryRef := createRegistry(ctx, t)

			// We want to pull the package and sure the content is the same as the local package
			layoutExpected, err := layout.LoadFromTar(ctx, tc.path, layout.PackageLayoutOptions{Filter: filters.Empty()})
			require.NoError(t, err)

			// Publish test package
			published, err := PublishPackageToRegistry(ctx, layoutExpected, registryRef, tc.opts)
			require.NoError(t, err)
			require.Equal(t, tc.expectedTag, published.Reference.Tag())

			expectedPkg := layoutExpected.Definition()
			expectedPkg.Build = api.BuildData{}

			layoutActual := pullFromRemote(ctx, t, published.Reference.String(), "amd64", "", t.TempDir(), defaultTestRemoteOptions())
			actualPkg := layoutActual.Definition()
			actualPkg.Build = api.BuildData{}
			require.Equal(t, expectedPkg, actualPkg, "Uploaded package is not identical to downloaded package")
		})
	}
}

func TestPublishPackageDirectoryNameCollision(t *testing.T) {
	ctx := testutil.TestContext(t)
	pkgPath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkg, err := layout.LoadFromTar(ctx, pkgPath, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })

	// The publish must preserve a working-directory entry named after the package.
	t.Chdir(t.TempDir())
	collisionDir := pkg.Definition().Metadata.Name
	require.NoError(t, os.Mkdir(collisionDir, 0o755))
	sentinel := filepath.Join(collisionDir, "keep.txt")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0o600))

	_, err = PublishPackageToRegistry(ctx, pkg, createRegistry(ctx, t), PublishPackageOptions{
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)
	got, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	require.Equal(t, "keep", string(got))
}

func TestPublishPackageDeterministic(t *testing.T) {
	tt := []struct {
		name string
		path string
		opts PublishPackageOptions
	}{
		{
			name: "Publish package",
			path: filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"),
			opts: PublishPackageOptions{
				RemoteOptions: defaultTestRemoteOptions(),
			},
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			registryRef := createRegistry(ctx, t)

			// We want to pull the package and sure the content is the same as the local package
			layoutExpected, err := layout.LoadFromTar(ctx, tc.path, layout.PackageLayoutOptions{Filter: filters.Empty()})
			require.NoError(t, err)

			// Publish test package
			published, err := PublishPackageToRegistry(ctx, layoutExpected, registryRef, tc.opts)
			require.NoError(t, err)

			// Attempt to get the digest
			platform := zoci.PlatformForArch(layoutExpected.Definition().Build.Architecture)
			remote, err := zoci.NewRemote(ctx, published.Reference, platform, zoci.RemoteClientOptions{
				RemoteOptions: tc.opts.RemoteOptions,
			})
			require.NoError(t, err)
			desc, err := remote.ResolveRoot(ctx)
			require.NoError(t, err)
			expectedDigest := desc.Digest.String()

			// Re-publish the package to ensure the digest does not change
			_, err = PublishPackageToRegistry(ctx, layoutExpected, registryRef, tc.opts)
			require.NoError(t, err)

			latestDesc, err := remote.ResolveRoot(ctx)
			require.NoError(t, err)

			require.Equal(t, expectedDigest, latestDesc.Digest.String(), "Original digest is not the same as the latest")
		})
	}
}

func TestCopyPackageToRegistryPinnedSourceToTag(t *testing.T) {
	ctx := testutil.TestContext(t)
	remoteOptions := defaultTestRemoteOptions()
	pkgPath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkg, err := layout.LoadFromTar(ctx, pkgPath, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })

	published, err := PublishPackageToRegistry(ctx, pkg, createRegistry(ctx, t), PublishPackageOptions{RemoteOptions: remoteOptions})
	require.NoError(t, err)
	src := published.Reference
	repo := testutil.NewRepo(t, src.Registry()+"/"+src.Repository())
	index, err := repo.Resolve(ctx, src.Tag())
	require.NoError(t, err)
	src = testutil.OCIReference(t, src.Registry(), src.Repository(), "absent-source-tag", index.Digest.String())

	namespace := createRegistry(ctx, t)
	dst := testutil.OCIReference(t, namespace.Registry(), namespace.Path()+"/"+pkg.Definition().Metadata.Name, "copied", "")
	arch := pkg.Definition().Build.Architecture
	require.NoError(t, CopyPackageToRegistry(ctx, src, dst, PublishFromOCIOptions{
		RemoteOptions: remoteOptions,
		Architecture:  arch,
	}))

	pulled := pullFromRemote(ctx, t, dst.String(), arch, "", t.TempDir(), remoteOptions)
	t.Cleanup(func() { require.NoError(t, pulled.Cleanup()) })
	require.Equal(t, pkg.Definition(), pulled.Definition())
}

func TestCopyPackageToRegistryTransportNegotiation(t *testing.T) {
	const (
		username = "source-user"
		password = "source-password"
	)

	ctx := testutil.TestContext(t)
	sourceAddress := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
	destinationAddress := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	setDockerConfig(t, map[string]bool{sourceAddress: true}, username, password)

	layoutExpected, err := layout.LoadFromTar(ctx, filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"), layout.PackageLayoutOptions{})
	require.NoError(t, err)

	published, err := PublishPackageToRegistry(ctx, layoutExpected, testutil.OCINamespace(t, sourceAddress, "my-namespace"), PublishPackageOptions{
		RemoteOptions: types.RemoteOptions{InsecureSkipTLSVerify: true},
	})
	require.NoError(t, err)

	sourceRef := published.Reference
	destinationRef := testutil.OCIReference(t, destinationAddress, sourceRef.Repository(), sourceRef.Tag(), "")
	remoteOptions := types.RemoteOptions{
		PlainHTTP:             true,
		InsecureSkipTLSVerify: true,
	}
	require.NoError(t, CopyPackageToRegistry(ctx, sourceRef, destinationRef, PublishFromOCIOptions{
		Architecture:  layoutExpected.Definition().Build.Architecture,
		RemoteOptions: remoteOptions,
	}))

	layoutActual := pullFromRemote(ctx, t, destinationRef.String(), layoutExpected.Definition().Build.Architecture, "", t.TempDir(), types.RemoteOptions{PlainHTTP: true})
	require.Equal(t, layoutExpected.Definition(), layoutActual.Definition(), "copied package must retain metadata and layers")
}

func TestCopyPackageToRegistryWithPlainHTTPSourceAndMTLSDestination(t *testing.T) {
	ctx := ocischeme.WithNegotiator(testutil.TestContext(t), ocischeme.New(ocischeme.Options{}))
	source := createRegistry(ctx, t)
	destination, destinationTLS := testutil.SetupInMemoryRegistryMTLS(ctx, t)
	pkg, err := layout.LoadFromTar(ctx, filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"), layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })

	remoteOptions := types.RemoteOptions{PlainHTTP: true}
	published, err := PublishPackageToRegistry(ctx, pkg, source, PublishPackageOptions{RemoteOptions: remoteOptions})
	require.NoError(t, err)
	sourceRef := published.Reference
	destinationRef := testutil.OCIReference(t, destination, sourceRef.Repository(), sourceRef.Tag(), sourceRef.Digest())
	opts := PublishFromOCIOptions{
		Architecture:  pkg.Definition().Build.Architecture,
		RemoteOptions: remoteOptions,
	}
	require.ErrorContains(t, CopyPackageToRegistry(ctx, sourceRef, destinationRef, opts), "could not instantiate destination remote")

	opts.DestinationRegistryTLS = &destinationTLS
	require.NoError(t, CopyPackageToRegistry(ctx, sourceRef, destinationRef, opts))
	copied, err := LoadPackage(ctx, "oci://"+destinationRef.String(), LoadOptions{
		Architecture: opts.Architecture,
		RegistryTLS:  &destinationTLS,
		CachePath:    t.TempDir(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, copied.Cleanup()) })
	require.Equal(t, pkg.Definition(), copied.Definition())
}

func TestSignOCITransportNegotiation(t *testing.T) {
	const (
		username = "source-user"
		password = "source-password"
	)

	ctx := testutil.TestContext(t)
	sourceAddress := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	destinationAddress := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
	setDockerConfig(t, map[string]bool{destinationAddress: true}, username, password)

	layoutExpected, err := layout.LoadFromTar(ctx, filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"), layout.PackageLayoutOptions{})
	require.NoError(t, err)

	source, err := PublishPackageToRegistry(ctx, layoutExpected, testutil.OCINamespace(t, sourceAddress, "my-namespace"), PublishPackageOptions{
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
	})
	require.NoError(t, err)

	remoteOptions := types.RemoteOptions{
		PlainHTTP:             true,
		InsecureSkipTLSVerify: true,
	}
	packagePath, err := Pull(ctx, source.Reference.String(), t.TempDir(), PullOptions{
		Architecture:  layoutExpected.Definition().Build.Architecture,
		RemoteOptions: remoteOptions,
		CachePath:     t.TempDir(),
	})
	require.NoError(t, err)

	sourceLayout, err := LoadPackage(ctx, packagePath, LoadOptions{
		Architecture: layoutExpected.Definition().Build.Architecture,
		Filter:       filters.Empty(),
		CachePath:    t.TempDir(),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, sourceLayout.Cleanup())
	})

	signOpts := signing.DefaultSignBlobOptions()
	signOpts.Key = filepath.Join("testdata", "publish", "cosign.key")
	signOpts.Password = "password"
	require.NoError(t, sourceLayout.SignPackage(ctx, &signOpts))

	destination, err := PublishPackageToRegistry(ctx, sourceLayout, testutil.OCINamespace(t, destinationAddress, source.Reference.Repository()), PublishPackageOptions{
		RemoteOptions: remoteOptions,
	})
	require.NoError(t, err)

	layoutActual := pullFromRemote(ctx, t, destination.Reference.String(), layoutExpected.Definition().Build.Architecture, filepath.Join("testdata", "publish", "cosign.pub"), t.TempDir(), types.RemoteOptions{
		InsecureSkipTLSVerify: true,
	})
	require.Equal(t, sourceLayout.Definition(), layoutActual.Definition(), "signed package must retain metadata and layers")
	require.FileExists(t, filepath.Join(layoutActual.DirPath(), layout.Bundle))
}

func setDockerConfig(t *testing.T, registryAddresses map[string]bool, username, password string) {
	t.Helper()

	auths := map[string]map[string]string{}
	for registryAddress, includeCredentials := range registryAddresses {
		if includeCredentials {
			auths[registryAddress] = map[string]string{
				"auth": base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", username, password))),
			}
		}
	}
	config, err := json.Marshal(map[string]any{"auths": auths})
	require.NoError(t, err)

	dockerConfig := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dockerConfig, "config.json"), config, 0o600))
	t.Setenv("DOCKER_CONFIG", dockerConfig)
}

func TestPullOCIConnectedExcludesImages(t *testing.T) {
	ctx := testutil.TestContext(t)
	registryRef := createRegistry(ctx, t)

	tarPath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	layoutExpected, err := layout.LoadFromTar(ctx, tarPath, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)

	published, err := PublishPackageToRegistry(ctx, layoutExpected, registryRef, PublishPackageOptions{
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)

	// Pull with Connected=true — image layers should be excluded
	pkgLayout, err := pullOCI(ctx, pullOCIOptions{
		Source:       published.Reference.String(),
		Architecture: "amd64",
		Filter:       filters.Empty(),
		Connected:    true,
		RemoteClientOptions: zoci.RemoteClientOptions{
			CachePath:     t.TempDir(),
			RemoteOptions: defaultTestRemoteOptions(),
		},
	})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, pkgLayout.Cleanup())
	}()

	_, err = os.Stat(pkgLayout.GetImageDirPath())
	require.ErrorIs(t, err, os.ErrNotExist, "images directory should not exist when pulled with Connected=true")

	// Pull without Connected — image layers should be present
	pkgLayoutFull, err := pullOCI(ctx, pullOCIOptions{
		Source:       published.Reference.String(),
		Architecture: "amd64",
		Filter:       filters.Empty(),
		Connected:    false,
		RemoteClientOptions: zoci.RemoteClientOptions{
			CachePath:     t.TempDir(),
			RemoteOptions: defaultTestRemoteOptions(),
		},
	})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, pkgLayoutFull.Cleanup())
	}()

	_, err = os.Stat(pkgLayoutFull.GetImageDirPath())
	require.NoError(t, err, "images directory should exist when pulled without Connected")
}

func TestCopyPackageDestinationPrecedence(t *testing.T) {
	ctx := testutil.TestContext(t)
	remoteOptions := defaultTestRemoteOptions()
	packagePath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkg, err := layout.LoadFromTar(ctx, packagePath, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })
	published, err := PublishPackageToRegistry(ctx, pkg, createRegistry(ctx, t), PublishPackageOptions{RemoteOptions: remoteOptions})
	require.NoError(t, err)
	sourceRef := published.Reference
	index, err := testutil.NewRepo(t, sourceRef.Registry()+"/"+sourceRef.Repository()).Resolve(ctx, sourceRef.Tag())
	require.NoError(t, err)
	// The source tag is intentionally absent from the registry to exercise the digest pin.
	sourceRef = testutil.OCIReference(t, sourceRef.Registry(), sourceRef.Repository(), "source-tag", index.Digest.String())
	platform := zoci.PlatformForArch(pkg.Definition().Build.Architecture)
	options := zoci.RemoteClientOptions{RemoteOptions: remoteOptions}
	source, err := zoci.NewRemote(ctx, sourceRef, platform, options)
	require.NoError(t, err)

	for _, tc := range []struct {
		name           string
		override       string
		destinationTag string
		want           string
	}{
		{name: "explicit override", override: "override", destinationTag: "dst-tag", want: "override"},
		{name: "destination tag", destinationTag: "dst-tag", want: "dst-tag"},
		{name: "source tag", want: "source-tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			destinationRef := testutil.OCIReference(t, createRegistry(ctx, t).Registry(), "test", tc.destinationTag, "")
			destination, err := zoci.NewRemote(ctx, destinationRef, platform, options)
			require.NoError(t, err)
			require.NoError(t, zoci.CopyPackage(ctx, source, destination, zoci.PublishOptions{Tag: tc.override, Retries: 1}))
			published, err := destination.Repo().Resolve(ctx, tc.want)
			require.NoError(t, err)
			require.Equal(t, index.Digest, published.Digest)
		})
	}
}

func TestCopyPackageToRegistryByDigest(t *testing.T) {
	ctx := testutil.TestContext(t)
	remoteOptions := defaultTestRemoteOptions()
	sourceNamespace := createRegistry(ctx, t)
	var source ref.Reference
	for _, arch := range []string{"amd64", "arm64"} {
		location, err := Create(ctx, "../../test/packages/11-simple-package", "oci://"+sourceNamespace.String(), CreateOptions{
			Architecture:  arch,
			CachePath:     t.TempDir(),
			SkipSBOM:      true,
			RemoteOptions: remoteOptions,
		})
		require.NoError(t, err)
		source, err = ref.Parse(location)
		require.NoError(t, err)
	}
	repo := testutil.NewRepo(t, source.Registry()+"/"+source.Repository())
	index, err := repo.Resolve(ctx, source.Tag())
	require.NoError(t, err)
	platform := zoci.PlatformForArch("amd64")
	manifest, err := oras.Resolve(ctx, repo, source.Tag(), oras.ResolveOptions{TargetPlatform: &platform})
	require.NoError(t, err)
	opts := PublishFromOCIOptions{Architecture: platform.Architecture, RemoteOptions: remoteOptions, Retries: 1}

	for _, tc := range []struct {
		name              string
		sourceDigest      string
		destinationDigest string
	}{
		{name: "manifest pin", sourceDigest: manifest.Digest.String()},
		{name: "multi-platform index pin", sourceDigest: index.Digest.String(), destinationDigest: index.Digest.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := testutil.OCIReference(t, source.Registry(), source.Repository(), "", tc.sourceDigest)
			dst := testutil.OCIReference(t, createRegistry(ctx, t).Registry(), source.Repository(), "", tc.destinationDigest)
			require.NoError(t, CopyPackageToRegistry(ctx, src, dst, opts))

			destination := testutil.NewRepo(t, dst.Registry()+"/"+dst.Repository())
			root, report, err := oras.Verify(ctx, destination, tc.sourceDigest, oras.DefaultVerifyOptions)
			require.NoError(t, err)
			require.Equal(t, tc.sourceDigest, root.Digest.String())
			require.Empty(t, report.Failed)
			err = destination.Tags(ctx, "", func(tags []string) error {
				require.Empty(t, tags)
				return nil
			})
			if err != nil {
				// Distribution returns 404 for a repository published only by digest.
				var response *errcode.ErrorResponse
				require.ErrorAs(t, err, &response)
				require.Equal(t, http.StatusNotFound, response.StatusCode)
			}
		})
	}

	t.Run("rejects a mismatched destination digest before copying", func(t *testing.T) {
		dst := testutil.OCIReference(t, createRegistry(ctx, t).Registry(), source.Repository(), "", manifest.Digest.String())
		err := CopyPackageToRegistry(ctx, source, dst, opts)
		require.ErrorContains(t, err, "destination digest "+dst.Digest()+" does not match source digest "+index.Digest.String())

		destination := testutil.NewRepo(t, dst.Registry()+"/"+dst.Repository())
		exists, err := destination.Exists(ctx, manifest)
		require.NoError(t, err)
		require.False(t, exists)
	})

	t.Run("verifies every platform before copying the full index", func(t *testing.T) {
		signOpts := signing.DefaultSignBlobOptions()
		signOpts.Key = filepath.Join("testdata", "publish", "cosign.key")
		signOpts.Password = "password"
		verifyOpts := signing.DefaultVerifyBlobOptions()
		verifyOpts.Key = filepath.Join("testdata", "publish", "cosign.pub")
		copyOpts := opts
		copyOpts.Verification = &CopyPackageVerificationOptions{
			Strategy:          layout.VerifyAlways,
			VerifyBlobOptions: &verifyOpts,
			CachePath:         t.TempDir(),
		}
		signPlatform := func(architecture string) {
			t.Helper()
			pkg, err := LoadPackage(ctx, source.String(), LoadOptions{
				Architecture:  architecture,
				CachePath:     t.TempDir(),
				RemoteOptions: remoteOptions,
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })
			require.NoError(t, pkg.SignPackage(ctx, &signOpts))
			_, err = PublishPackageToRegistry(ctx, pkg, sourceNamespace, PublishPackageOptions{RemoteOptions: remoteOptions})
			require.NoError(t, err)
		}
		dst := testutil.OCIReference(t, createRegistry(ctx, t).Registry(), source.Repository(), "", "")
		destination := testutil.NewRepo(t, dst.Registry()+"/"+dst.Repository())

		signPlatform("amd64")
		mixedIndex, err := repo.Resolve(ctx, source.Tag())
		require.NoError(t, err)
		mixedSource := testutil.OCIReference(t, source.Registry(), source.Repository(), "", mixedIndex.Digest.String())
		require.ErrorContains(t, CopyPackageToRegistry(ctx, mixedSource, dst, copyOpts), "package is not signed")
		exists, err := destination.Exists(ctx, mixedIndex)
		require.NoError(t, err)
		require.False(t, exists)

		signPlatform("arm64")
		signedIndex, err := repo.Resolve(ctx, source.Tag())
		require.NoError(t, err)
		signedSource := testutil.OCIReference(t, source.Registry(), source.Repository(), "", signedIndex.Digest.String())
		require.NoError(t, CopyPackageToRegistry(ctx, signedSource, dst, copyOpts))
		root, report, err := oras.Verify(ctx, destination, signedIndex.Digest.String(), oras.DefaultVerifyOptions)
		require.NoError(t, err)
		require.Equal(t, signedIndex.Digest, root.Digest)
		require.Empty(t, report.Failed)
	})
}
