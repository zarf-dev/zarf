// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestFindCosignArtifactsWithRegistryTLS(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	address, registryTLS := testutil.SetupInMemoryRegistryMTLS(ctx, t)
	source := testutil.OCIReference(t, address, "example", "v1", "")
	remote, err := oci.NewRemote(ctx, source, ocispec.Platform{}, oci.RemoteOptions{RegistryTLS: &registryTLS})
	require.NoError(t, err)

	repo := remote.Repo()
	image := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	signature := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	sbom := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	prefix := "sha256-" + image.Digest.Encoded()
	require.NoError(t, repo.Tag(ctx, signature, "v1"))
	require.NoError(t, repo.Tag(ctx, image, "v1"))
	require.NoError(t, repo.Tag(ctx, signature, prefix+".sig"))
	require.NoError(t, repo.Tag(ctx, sbom, prefix+".sbom"))

	subject, err := repo.Resolve(ctx, source.Tag())
	require.NoError(t, err)
	require.Equal(t, image.Digest, subject.Digest)
	require.NoError(t, repo.Tag(ctx, sbom, "v1"))

	artifacts, err := remote.FindCosignArtifacts(ctx, subject.Digest, oci.CosignSBOM, oci.CosignAttestation, oci.CosignSignature)
	require.NoError(t, err)
	require.Equal(t, []oci.TaggedArtifact{
		{Reference: testutil.OCIReference(t, address, "example", prefix+".sbom", ""), Descriptor: sbom},
		{Reference: testutil.OCIReference(t, address, "example", prefix+".sig", ""), Descriptor: signature},
	}, artifacts)

	require.NoError(t, repo.Tag(ctx, sbom, prefix+".sig"))
	_, err = content.FetchAll(ctx, remote, artifacts[1].Descriptor)
	require.NoError(t, err)
}

func TestFindCosignArtifactsReturnsRegistryError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	address := strings.TrimPrefix(server.URL, "http://")
	remote, err := oci.NewRemote(ctx, testutil.OCIReference(t, address, "example", "", ""), ocispec.Platform{}, oci.RemoteOptions{PlainHTTP: true})
	require.NoError(t, err)
	_, err = remote.FindCosignArtifacts(ctx, digest.FromString("subject"), oci.CosignSignature)
	require.ErrorContains(t, err, "403")
}

func TestFindCosignArtifactsRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	remote, err := oci.NewRemote(ctx, testutil.OCIReference(t, "registry.example", "example", "v1", ""), ocispec.Platform{}, oci.RemoteOptions{})
	require.NoError(t, err)
	_, err = remote.FindCosignArtifacts(ctx, "", oci.CosignSignature)
	require.ErrorContains(t, err, "invalid subject digest")
	_, err = remote.FindCosignArtifacts(ctx, digest.FromString("subject"), oci.CosignArtifactKind("unknown"))
	require.ErrorContains(t, err, "unknown Cosign artifact kind")
}
