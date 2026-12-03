// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // Read published content with the legacy SDK to verify interoperability.
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
	_ "modernc.org/sqlite"
)

func TestPushPackage(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	pkg := buildVirtualPackage(ctx, t)

	pkgLayout, err := layout.LoadFromTar(ctx, pkg.packagePath, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)

	pkgDefinition := pkgLayout.Definition()
	platform := oci.PlatformForArch(pkgDefinition.Build.Architecture)
	remote, err := zoci.NewRemote(ctx, pkg.registryAddr+"/"+pkgDefinition.Metadata.Name+":"+pkgDefinition.Metadata.Version, platform, zoci.RemoteClientOptions{
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
	})
	require.NoError(t, err)

	desc, err := remote.PushPackage(ctx, pkgLayout, zoci.PublishOptions{
		OCIConcurrency: 3,
		Retries:        1,
	})
	require.NoError(t, err)
	require.NotEmpty(t, desc.Digest.String())
	require.Positive(t, desc.Size)

	fetchedRoot, err := remote.FetchRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, layout.ZarfConfigMediaType, fetchedRoot.Config.MediaType)

	configBytes, err := remote.FetchLayer(ctx, fetchedRoot.Config)
	require.NoError(t, err)
	var configPkg v1alpha1.ZarfPackage
	require.NoError(t, json.Unmarshal(configBytes, &configPkg))
	require.Equal(t, pkgLayout.Definition().Metadata.Name, configPkg.Metadata.Name)
	require.Equal(t, pkgLayout.Definition().Metadata.Version, configPkg.Metadata.Version)
}

func TestPublishAndCopyWithZarfReferences(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	pkg := buildVirtualPackage(ctx, t)
	pkgLayout, err := layout.LoadFromTar(ctx, pkg.packagePath, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	remoteOptions := types.RemoteOptions{PlainHTTP: true}
	source, err := packager.PublishPackageTo(ctx, pkgLayout, ociv2.Reference{Registry: pkg.registryAddr}, packager.PublishPackageOptions{
		RemoteOptions: remoteOptions,
		Tag:           "source-tag",
	})
	require.NoError(t, err)
	require.Equal(t, pkgLayout.Definition().Metadata.Name, source.Repository)
	require.Equal(t, "source-tag", source.Tag)

	destination := ociv2.Reference{Registry: pkg.registryAddr, Repository: "copies/" + source.Repository, Tag: "copied-tag"}
	sourceByDigest := source
	sourceByDigest.Tag = "missing-tag"
	sourceByDigest.Digest = pkgLayout.Digest()
	arch := pkgLayout.Definition().Build.Architecture
	require.NoError(t, packager.CopyPackage(ctx, sourceByDigest, destination, packager.PublishFromOCIOptions{
		Architecture:  arch,
		RemoteOptions: remoteOptions,
	}))

	platform := oci.PlatformForArch(arch)
	packageRemoteOptions := zoci.PackageRemoteOptions{RemoteOptions: remoteOptions}
	copied, err := zoci.NewPackageRemote(ctx, destination, platform, packageRemoteOptions)
	require.NoError(t, err)
	desc, err := copied.ResolveRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, pkgLayout.Digest(), desc.Digest.String())

	// The copy must transfer the package content as well as create the tag.
	pulled, err := packager.LoadPackage(ctx, "oci://"+destination.String(), packager.LoadOptions{
		Architecture:         arch,
		CachePath:            t.TempDir(),
		Filter:               filters.Empty(),
		RemoteOptions:        remoteOptions,
		VerificationStrategy: layout.VerifyNever,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pulled.Cleanup()) })
	require.Equal(t, pkgLayout.Definition().Metadata.Name, pulled.Definition().Metadata.Name)

	destination.Tag = source.Tag
	untagged, err := zoci.NewPackageRemote(ctx, destination, platform, packageRemoteOptions)
	require.NoError(t, err)
	_, err = untagged.ResolveRoot(ctx)
	require.ErrorIs(t, err, ociv2.ErrNotFound)
}

func TestPackageCopyDestination(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	pkg := buildVirtualPackage(ctx, t)
	pkgLayout, err := layout.LoadFromTar(ctx, pkg.packagePath, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	remoteOptions := types.RemoteOptions{PlainHTTP: true}
	options := zoci.PackageRemoteOptions{RemoteOptions: remoteOptions}
	source, err := packager.PublishPackageTo(ctx, pkgLayout, ociv2.Reference{Registry: pkg.registryAddr}, packager.PublishPackageOptions{
		RemoteOptions: remoteOptions,
		Tag:           "candidate",
	})
	require.NoError(t, err)
	platform := oci.PlatformForArch(pkgLayout.Definition().Build.Architecture)
	sourceRemote, err := zoci.NewPackageRemote(ctx, source, platform, options)
	require.NoError(t, err)
	sourceManifest, err := sourceRemote.ResolveRoot(ctx)
	require.NoError(t, err)
	destination := ociv2.Reference{Registry: pkg.registryAddr, Repository: "copies/" + source.Repository, Tag: "release"}

	t.Run("uses the destination tag and derives the package platform", func(t *testing.T) {
		dst, err := zoci.NewPackageRemote(ctx, destination, ocispec.Platform{}, options)
		require.NoError(t, err)
		require.NoError(t, dst.CopyFrom(ctx, sourceRemote, zoci.CopyOptions{}))

		released, err := zoci.NewPackageRemote(ctx, destination, platform, options)
		require.NoError(t, err)
		manifest, err := released.ResolveRoot(ctx)
		require.NoError(t, err)
		require.Equal(t, sourceManifest.Digest, manifest.Digest)

		candidate := destination
		candidate.Tag = source.Tag
		unpublished, err := zoci.NewPackageRemote(ctx, candidate, platform, options)
		require.NoError(t, err)
		_, err = unpublished.ResolveRoot(ctx)
		require.ErrorIs(t, err, ociv2.ErrNotFound)
	})

	t.Run("rejects a destination without an unambiguous tag", func(t *testing.T) {
		for _, ref := range []ociv2.Reference{
			{Registry: destination.Registry, Repository: destination.Repository},
			{Registry: destination.Registry, Repository: destination.Repository, Tag: destination.Tag, Digest: sourceManifest.Digest.String()},
		} {
			dst, err := zoci.NewPackageRemote(ctx, ref, platform, options)
			require.NoError(t, err)
			require.ErrorIs(t, dst.CopyFrom(ctx, sourceRemote, zoci.CopyOptions{}), ociv2.ErrInvalidReference)
		}
	})

	t.Run("rejects an architecture mismatch even for a digest source", func(t *testing.T) {
		wrongArch := "arm64"
		if platform.Architecture == wrongArch {
			wrongArch = "amd64"
		}
		wrongPlatform := oci.PlatformForArch(wrongArch)
		pinned := source
		pinned.Tag, pinned.Digest = "", sourceManifest.Digest.String()
		src, err := zoci.NewPackageRemote(ctx, pinned, wrongPlatform, options)
		require.NoError(t, err)
		mismatch := destination
		mismatch.Repository = "mismatch/" + source.Repository
		dst, err := zoci.NewPackageRemote(ctx, mismatch, wrongPlatform, options)
		require.NoError(t, err)
		require.ErrorContains(t, dst.CopyFrom(ctx, src, zoci.CopyOptions{}), "does not match source package platform")

		exists, err := testutil.NewRepo(t, mismatch.String()).Exists(ctx, sourceManifest)
		require.NoError(t, err)
		require.False(t, exists, "destination should receive no manifest on a platform mismatch")
	})

	t.Run("legacy copy still defaults to the source tag", func(t *testing.T) {
		legacyOptions := zoci.RemoteClientOptions{RemoteOptions: remoteOptions}
		src, err := zoci.NewRemote(ctx, source.String(), platform, legacyOptions)
		require.NoError(t, err)
		legacy := destination
		legacy.Repository = "legacy/" + source.Repository
		dst, err := zoci.NewRemote(ctx, legacy.String(), platform, legacyOptions)
		require.NoError(t, err)
		require.NoError(t, zoci.CopyPackage(ctx, src, dst, zoci.PublishOptions{}))
		legacy.Tag = source.Tag
		copied, err := zoci.NewPackageRemote(ctx, legacy, platform, options)
		require.NoError(t, err)
		manifest, err := copied.ResolveRoot(ctx)
		require.NoError(t, err)
		require.Equal(t, sourceManifest.Digest, manifest.Digest)
	})
}

func TestPushPackageManifestReadAfterWrite(t *testing.T) {
	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo := testutil.NewRepo(t, address+"/multi-component:0.0.1")
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: address})

	// Return a 404 on the first read of a manifest after it is uploaded by
	// digest. Publishing uses the local descriptor to update the version index.
	var unreadable sync.Map
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.Method == http.MethodPut && resp.StatusCode == http.StatusCreated &&
			strings.Contains(resp.Request.URL.Path, "/manifests/sha256:") {
			unreadable.Store(resp.Request.URL.Path, struct{}{})
		}
		return nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if _, pending := unreadable.LoadAndDelete(r.URL.Path); pending {
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	destination := repo.Reference
	destination.Registry = strings.TrimPrefix(server.URL, "http://")

	expected := map[string]string{}
	for _, arch := range []string{"amd64", "arm64"} {
		packagePath, err := packager.Create(ctx, "testdata/multi-component", t.TempDir(), packager.CreateOptions{
			Architecture: arch,
			CachePath:    t.TempDir(),
			SkipSBOM:     true,
		})
		require.NoError(t, err)
		pkgLayout, err := layout.LoadFromTar(ctx, packagePath, layout.PackageLayoutOptions{})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
		expected[arch] = pkgLayout.Digest()

		remote, err := zoci.NewRemote(ctx, destination.String(), oci.PlatformForArch(arch), zoci.RemoteClientOptions{
			RemoteOptions: types.RemoteOptions{PlainHTTP: true},
		})
		require.NoError(t, err)

		desc, err := remote.PushPackage(ctx, pkgLayout, zoci.PublishOptions{Retries: 1})
		require.NoError(t, err, "publishing %s must tolerate an unreadable newly uploaded manifest", arch)
		require.Equal(t, pkgLayout.Digest(), desc.Digest.String())
		manifest, err := oci.FetchUnmarshal[ocispec.Manifest](ctx, repo, json.Unmarshal, desc)
		require.NoError(t, err)
		localManifest, err := pkgLayout.OCIManifest()
		require.NoError(t, err)
		require.Equal(t, *localManifest, manifest)
	}

	desc, err := repo.Resolve(ctx, repo.Reference.Reference)
	require.NoError(t, err)
	index, err := oci.FetchUnmarshal[ocispec.Index](ctx, repo, json.Unmarshal, desc)
	require.NoError(t, err)
	require.Len(t, index.Manifests, len(expected))
	actual := map[string]string{}
	for _, manifest := range index.Manifests {
		require.NotNil(t, manifest.Platform)
		actual[manifest.Platform.Architecture] = manifest.Digest.String()
	}
	require.Equal(t, expected, actual)
}
