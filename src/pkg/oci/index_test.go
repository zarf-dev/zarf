// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
)

func TestUpdateIndexWithDescriptor(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	host := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	repo := testutil.NewRepo(t, host+"/components")
	manifest := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")

	index, err := UpdateIndexWithDescriptor(ctx, repo, "example", ocispec.Platform{Architecture: "amd64"}, manifest)
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, index.MediaType)
	_, err = repo.Resolve(ctx, "example")
	require.ErrorIs(t, err, errdef.ErrNotFound)

	resolved, err := repo.Resolve(ctx, index.Digest.String())
	require.NoError(t, err)
	require.Equal(t, index, resolved)
}

func TestUpdateIndexWithDescriptorRejectsMismatchedContent(t *testing.T) {
	t.Parallel()

	expected := []byte(`{"schemaVersion":2,"manifests":[]}`)
	received := []byte(`{"schemaVersion":3,"manifests":[]}`)
	descriptor := content.NewDescriptorFromBytes(ocispec.MediaTypeImageIndex, expected)
	repo := &remote.Repository{
		Client: staticResponseClient{
			body:   received,
			digest: descriptor.Digest.String(),
		},
		Reference: registry.Reference{Registry: "example.com", Repository: "components"},
	}

	_, err := UpdateIndexWithDescriptor(t.Context(), repo, "example", ocispec.Platform{Architecture: "amd64"}, descriptor)
	require.ErrorIs(t, err, content.ErrMismatchedDigest)
}

type staticResponseClient struct {
	body   []byte
	digest string
}

func (c staticResponseClient) Do(request *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(len(c.body)),
		Header: http.Header{
			"Content-Type":          []string{ocispec.MediaTypeImageIndex},
			"Docker-Content-Digest": []string{c.digest},
		},
		Body:    io.NopCloser(bytes.NewReader(c.body)),
		Request: request,
	}, nil
}
