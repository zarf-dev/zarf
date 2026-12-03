// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/errdef"
)

func TestResolveReturnsIndex(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := testutil.SetupInMemoryRegistryDynamic(ctx, t) + "/packages"
	index := testutil.PushMultiArchIndex(ctx, t, repo, "release", []ocispec.Platform{oci.PlatformForArch("amd64")})
	remote, err := oci.NewOrasRemote(repo+":candidate", oci.PlatformForArch("amd64"), oci.WithPlainHTTP(true))
	require.NoError(t, err)

	desc, err := remote.Resolve(ctx, "release")
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, desc.MediaType)
	require.Equal(t, index, desc.Digest.String())
	exists, err := remote.Exists(ctx, desc)
	require.NoError(t, err)
	require.True(t, exists)

	_, err = remote.Resolve(ctx, "missing")
	require.ErrorIs(t, err, ociv2.ErrNotFound)
	require.ErrorIs(t, err, errdef.ErrNotFound)
}

func TestDiscoverRegistryReferrers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repoRef := testutil.SetupInMemoryRegistryDynamic(ctx, t) + "/packages"
	repo := testutil.NewRepo(t, repoRef)
	subject := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	remote, err := oci.NewOrasRemote(repoRef, oci.PlatformForArch("amd64"), oci.WithPlainHTTP(true))
	require.NoError(t, err)

	predecessors, err := remote.Predecessors(ctx, subject)
	require.NoError(t, err)
	require.Empty(t, predecessors)

	const signatureType = "application/vnd.example.signature"
	packOpts := oras.PackManifestOptions{Subject: &subject}
	signature, err := oras.PackManifest(ctx, repo, oras.PackManifestVersion1_1, signatureType, packOpts)
	require.NoError(t, err)
	attestation, err := oras.PackManifest(ctx, repo, oras.PackManifestVersion1_1, "application/vnd.example.attestation", packOpts)
	require.NoError(t, err)

	predecessors, err = remote.Predecessors(ctx, subject)
	require.NoError(t, err)
	require.Len(t, predecessors, 2)
	require.ElementsMatch(t, []digest.Digest{signature.Digest, attestation.Digest}, []digest.Digest{predecessors[0].Digest, predecessors[1].Digest})

	var filtered []ocispec.Descriptor
	require.NoError(t, remote.Referrers(ctx, subject, signatureType, func(page []ocispec.Descriptor) error {
		filtered = append(filtered, page...)
		return nil
	}))
	require.Len(t, filtered, 1)
	require.Equal(t, signature.Digest, filtered[0].Digest)
}

func TestResolveRootNotFound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := testutil.SetupInMemoryRegistryDynamic(ctx, t) + "/packages"
	testutil.PushMultiArchIndex(ctx, t, repo, "release", []ocispec.Platform{oci.PlatformForArch("amd64")})

	for _, tc := range []struct {
		name         string
		ref          string
		wantPlatform bool
	}{
		{name: "missing platform", ref: repo + ":release", wantPlatform: true},
		{name: "missing tag", ref: repo + ":missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, err := oci.NewOrasRemote(tc.ref, oci.PlatformForArch("arm64"), oci.WithPlainHTTP(true))
			require.NoError(t, err)

			_, err = remote.ResolveRoot(ctx)
			require.ErrorIs(t, err, ociv2.ErrNotFound)
			require.ErrorIs(t, err, errdef.ErrNotFound)
			if tc.wantPlatform {
				require.ErrorIs(t, err, ociv2.ErrPlatformNotFound)
			} else {
				require.NotErrorIs(t, err, ociv2.ErrPlatformNotFound)
			}
		})
	}
}

func TestResolveRootMissingPlatformConfig(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	registry := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	testutil.PushImage(ctx, t, registry+"/packages", "release")
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: registry})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead:
			// Force resolution through GET, which checks a single manifest's config.
			w.WriteHeader(http.StatusMethodNotAllowed)
		case strings.HasPrefix(r.URL.Path, "/v2/packages/blobs/"):
			http.NotFound(w, r)
		default:
			proxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)

	ref := strings.TrimPrefix(server.URL, "http://") + "/packages:release"
	remote, err := oci.NewOrasRemote(ref, ocispec.Platform{Architecture: "amd64"}, oci.WithPlainHTTP(true))
	require.NoError(t, err)

	_, err = remote.ResolveRoot(ctx)
	require.ErrorIs(t, err, ociv2.ErrNotFound)
	require.NotErrorIs(t, err, ociv2.ErrPlatformNotFound)
}

func TestReadMissingRegistryContent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ref := testutil.SetupInMemoryRegistryDynamic(ctx, t) + "/packages:missing"
	remote, err := oci.NewOrasRemote(ref, oci.PlatformForArch("amd64"), oci.WithPlainHTTP(true))
	require.NoError(t, err)
	desc := ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageLayer,
		Digest:    digest.FromString("missing"),
		Size:      int64(len("missing")),
	}

	_, err = remote.Fetch(ctx, desc)
	require.ErrorIs(t, err, ociv2.ErrNotFound)
	require.ErrorIs(t, err, errdef.ErrNotFound)

	err = remote.PullLayersToDir(ctx, t.TempDir(), []ocispec.Descriptor{desc}, 1)
	require.ErrorIs(t, err, ociv2.ErrNotFound)
	require.ErrorIs(t, err, errdef.ErrNotFound)
}
