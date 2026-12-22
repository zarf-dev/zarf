// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const testTarball = "testdata/load-package/compressed/zarf-package-test-amd64-0.0.1.tar.zst"

func TestPackageDigestTarball(t *testing.T) {
	ctx := testutil.TestContext(t)

	actual, err := PackageDigest(ctx, testTarball, PackageDigestOptions{})
	require.NoError(t, err)
	require.NoError(t, actual.Validate())
	require.Equal(t, digest.SHA256, actual.Algorithm())
}

// TestPackageDigestDeterministic pins the exact OCI manifest digest for the test
// package tarball. If this test fails after a code change it means the digest
// computation shifted, which would cause packages deployed with an older Zarf
// version to no longer match the digest stored in cluster state.
func TestPackageDigestDeterministic(t *testing.T) {
	const expectedDigest digest.Digest = "sha256:02b4fefb7469b1c156894198e44f804b647ffdc38e160624023d4897eb78401f"

	ctx := testutil.TestContext(t)

	actual, err := PackageDigest(ctx, testTarball, PackageDigestOptions{})
	require.NoError(t, err)
	require.Equal(t, expectedDigest, actual,
		"digest changed — this breaks cluster digest tracking for packages deployed with older Zarf versions; update expectedDigest only after confirming the change is intentional")
}

func TestPackageDigestOCI(t *testing.T) {
	const expectedDigest digest.Digest = "sha256:02b4fefb7469b1c156894198e44f804b647ffdc38e160624023d4897eb78401f"

	ctx := testutil.TestContext(t)
	registryRef := createRegistry(ctx, t)

	pkgLayout, err := layout.LoadFromTar(ctx, testTarball, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)

	published, err := PublishPackageToRegistry(ctx, pkgLayout, registryRef, PublishPackageOptions{
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)

	actual, err := PackageDigest(ctx, published.Reference.String(), PackageDigestOptions{
		Architecture:  pkgLayout.Definition().Build.Architecture,
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)
	require.Equal(t, expectedDigest, actual, "the OCI digest should match the expected digest after publishing and lookup with PackageDigest")
}

func testSignOpts() *signing.SignBlobOptions {
	opts := signing.DefaultSignBlobOptions()
	opts.Key = filepath.Join("testdata", "publish", "cosign.key")
	opts.Password = "password"
	return &opts
}

// TestPackageDigestSignedDiffersFromUnsigned verifies that the sig file is
// actually included in the manifest after signing — a regression where signing
// no longer updated the digest would silently break cluster state tracking.
func TestPackageDigestSignedDiffersFromUnsigned(t *testing.T) {
	ctx := testutil.TestContext(t)

	unsignedDigest, err := PackageDigest(ctx, testTarball, PackageDigestOptions{})
	require.NoError(t, err)

	pkgLayout, err := layout.LoadFromTar(ctx, testTarball, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)
	defer func() { require.NoError(t, pkgLayout.Cleanup()) }()

	require.NoError(t, pkgLayout.SignPackage(ctx, testSignOpts()))

	require.NotEqual(t, unsignedDigest, pkgLayout.Digest(),
		"signing should change the OCI manifest digest because the sig file is a new layer")
}

// TestPackageDigestSignedConsistency verifies that the locally computed digest
// for a signed package matches the manifest digest resolved from the registry.
// This catches regressions where computeManifest mishandles provenance files.
func TestPackageDigestSignedConsistency(t *testing.T) {
	ctx := testutil.TestContext(t)
	registryRef := createRegistry(ctx, t)

	pkgLayout, err := layout.LoadFromTar(ctx, testTarball, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)
	defer func() { require.NoError(t, pkgLayout.Cleanup()) }()

	require.NoError(t, pkgLayout.SignPackage(ctx, testSignOpts()))
	localDigest := pkgLayout.Digest()

	published, err := PublishPackageToRegistry(ctx, pkgLayout, registryRef, PublishPackageOptions{
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)

	ociURL := fmt.Sprintf("oci://%s", published.Reference.String())
	ociDigest, err := PackageDigest(ctx, ociURL, PackageDigestOptions{
		Architecture:  pkgLayout.Definition().Build.Architecture,
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)
	require.Equal(t, localDigest, ociDigest,
		"locally computed signed digest must match the manifest digest resolved from the OCI registry")
}

func TestPackageDigestPreservesRegistryManifest(t *testing.T) {
	ctx := testutil.TestContext(t)
	pkg, err := layout.LoadFromTar(ctx, testTarball, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })
	require.NoError(t, pkg.SignPackage(ctx, testSignOpts()))
	remoteOptions := defaultTestRemoteOptions()
	published, err := PublishPackageToRegistry(ctx, pkg, createRegistry(ctx, t), PublishPackageOptions{RemoteOptions: remoteOptions})
	require.NoError(t, err)
	remote, err := zoci.NewRemote(ctx, published.Reference, zoci.PlatformForArch("amd64"), zoci.RemoteClientOptions{RemoteOptions: remoteOptions})
	require.NoError(t, err)
	manifest, err := pkg.OCIManifest()
	require.NoError(t, err)
	// Equivalent JSON with different bytes has a distinct OCI identity. A pull
	// must retain this identity instead of reconstructing the local manifest.
	data, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	desc := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, data)
	require.NotEqual(t, pkg.Digest(), desc.Digest)
	require.NoError(t, remote.Repo().Manifests().PushReference(ctx, desc, bytes.NewReader(data), "formatted"))
	source := testutil.OCIReference(t, published.Reference.Registry(), published.Reference.Repository(), "formatted", "").String()
	actual, err := PackageDigest(ctx, source, PackageDigestOptions{Architecture: "amd64", RemoteOptions: remoteOptions})
	require.NoError(t, err)
	require.Equal(t, desc.Digest, actual)
	verify := signing.DefaultVerifyBlobOptions()
	verify.Key = filepath.Join("testdata", "publish", "cosign.pub")
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial=%t", partial), func(t *testing.T) {
			opts := LoadOptions{
				Architecture: "amd64", CachePath: t.TempDir(), RemoteOptions: remoteOptions,
				VerificationStrategy: layout.VerifyAlways, VerifyBlobOptions: &verify,
			}
			if partial {
				opts.LayerSelection = &zoci.LayerSelection{}
			}
			loaded, err := LoadPackage(ctx, source, opts)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, loaded.Cleanup()) })
			require.Equal(t, desc.Digest, loaded.Digest())
			require.False(t, loaded.IsPushable())
			component := filepath.Join(loaded.DirPath(), "components", "test.tar")
			if partial {
				require.NoFileExists(t, component)
			} else {
				require.FileExists(t, component)
			}
		})
	}
}

func TestPackageDigestErrors(t *testing.T) {
	ctx := context.Background()

	tt := []struct {
		name      string
		source    string
		opts      PackageDigestOptions
		expectErr string
	}{
		{
			name:      "unknown source type",
			source:    "/nonexistent/path/to/package",
			expectErr: "unknown source",
		},
		{
			name:      "cluster source without cluster connection",
			source:    "my-package",
			opts:      PackageDigestOptions{Cluster: nil},
			expectErr: "cluster connection is required",
		},
		{
			name:      "split tarball from missing file",
			source:    filepath.Join("testdata", "nonexistent.part000"),
			expectErr: "unable to reassemble",
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PackageDigest(ctx, tc.source, tc.opts)
			require.ErrorContains(t, err, tc.expectErr)
		})
	}
}

func TestPackageDigestCluster(t *testing.T) {
	ctx := testutil.TestContext(t)
	valid := digest.FromString("manifest")
	for _, tc := range []struct {
		name      string
		data      string
		namespace string
		wantErr   string
	}{
		{name: "valid", data: fmt.Sprintf(`{"digest":%q}`, valid)},
		{name: "namespace override", data: fmt.Sprintf(`{"digest":%q}`, valid), namespace: "tenant"},
		{name: "empty legacy", data: `{"digest":""}`, wantErr: "does not have a stored OCI manifest digest"},
		{name: "missing legacy", data: `{}`, wantErr: "does not have a stored OCI manifest digest"},
		{name: "invalid", data: `{"digest":"sha256:abc"}`, wantErr: "invalid deployed package digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secretName := "zarf-package-test"
			if tc.namespace != "" {
				secretName += "-override-" + tc.namespace
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "zarf"},
				Data:       map[string][]byte{"data": []byte(tc.data)},
			}
			actual, err := PackageDigest(ctx, "test", PackageDigestOptions{
				Cluster: &cluster.Cluster{Clientset: fake.NewClientset(secret)}, NamespaceOverride: tc.namespace,
			})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Empty(t, actual)
				return
			}
			require.NoError(t, err)
			require.Equal(t, valid, actual)
		})
	}
}
