// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package images provides functions for building and pushing images.
package images

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oras-project/oras-go/v3"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestPush(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name            string
		SourceDirectory string
		imageNames      []string
		namespace       string
		chunkSize       int64
		wantErr         string
	}{
		{
			name:            "push local images oras",
			SourceDirectory: "testdata/oras-oci-layout/images",
			imageNames: []string{
				"local-test:1.0.0",
				"localhost:9999/local-test:1.0.0",
				"ghcr.io/zarf-dev/images/hello-world:latest",
				"ghcr.io/stefanprodan/podinfo:sha256-57a654ace69ec02ba8973093b6a786faa15640575fbf0dbb603db55aca2ccec8.sig",
				"ghcr.io/stefanprodan/charts/podinfo:6.4.0",
				"hello-world@sha256:03b62250a3cb1abd125271d393fc08bf0cc713391eda6b57c02d1ef85efcc25c",
			},
		},
		{
			name:            "push image to namespace",
			SourceDirectory: "testdata/oras-oci-layout/images",
			imageNames: []string{
				"local-test:1.0.0",
			},
			namespace: "my-namespace",
		},
		{
			name:            "reject negative chunk size",
			SourceDirectory: "testdata/oras-oci-layout/images",
			imageNames:      []string{"local-test:1.0.0"},
			chunkSize:       -1,
			wantErr:         "blob upload chunk size cannot be negative",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Keep fixtures isolated from the OCI client's local writes.
			sourceDirectory := t.TempDir()
			require.NoError(t, os.CopyFS(sourceDirectory, os.DirFS(tc.SourceDirectory)))
			ctx := testutil.TestContext(t)
			address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
			if tc.namespace != "" {
				address = fmt.Sprintf("%s/%s", address, tc.namespace)
			}
			imageList := []transform.Image{}
			regInfo := state.RegistryInfo{
				Address: address,
			}

			for _, name := range tc.imageNames {
				ref, err := transform.ParseImageRef(name)
				require.NoError(t, err)
				imageList = append(imageList, ref)
			}

			// push images to registry
			opts := PushOptions{
				PlainHTTP:           true,
				BlobUploadChunkSize: tc.chunkSize,
			}
			err := Push(ctx, imageList, sourceDirectory, regInfo, opts)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)

			// Verify all images are in the repo
			for _, image := range tc.imageNames {
				checksumRef, err := transform.ImageTransformHost(address, image)
				require.NoError(t, err)
				verifyImageExists(ctx, t, checksumRef)
				ref, err := transform.ImageTransformHostWithoutChecksum(address, image)
				require.NoError(t, err)
				verifyImageExists(ctx, t, ref)
			}
		})
	}
}

func TestPushRequiresClusterForZarfManagedMTLS(t *testing.T) {
	t.Parallel()

	err := Push(context.Background(), []transform.Image{{Reference: "registry.example.com/repository:tag"}}, ".", state.RegistryInfo{
		Address:      "registry.example.com",
		MTLSStrategy: state.MTLSStrategyZarfManaged,
	}, PushOptions{})
	require.EqualError(t, err, "registry uses Zarf-managed mTLS, but no cluster is available to obtain its client certificate")
}

func TestPushChunksLargeImageBlobs(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	registry := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: registry})
	const chunkSize = 128
	var fullChunks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			if r.ContentLength == chunkSize {
				fullChunks.Add(1)
			}
			if r.ContentLength <= 0 || r.ContentLength > chunkSize {
				t.Errorf("PATCH content length %d outside configured chunk size %d", r.ContentLength, chunkSize)
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	sourceDirectory := t.TempDir()
	require.NoError(t, os.CopyFS(sourceDirectory, os.DirFS("testdata/oras-oci-layout/images")))
	image, err := transform.ParseImageRef("local-test:1.0.0")
	require.NoError(t, err)
	address := strings.TrimPrefix(server.URL, "http://")
	err = Push(ctx, []transform.Image{image}, sourceDirectory, state.RegistryInfo{Address: address}, PushOptions{
		PlainHTTP:           true,
		NoChecksum:          true,
		BlobUploadChunkSize: chunkSize,
	})
	require.NoError(t, err)
	require.Positive(t, fullChunks.Load(), "expected a PATCH with the configured chunk size")
	pushed, err := transform.ImageTransformHostWithoutChecksum(address, image.Reference)
	require.NoError(t, err)
	verifyImageExists(ctx, t, pushed)
}

func verifyImageExists(ctx context.Context, t *testing.T, image string) {
	artifact, err := ref.Parse(image)
	require.NoError(t, err)
	repo := testutil.NewRepo(t, artifact.Registry()+"/"+artifact.Repository())
	_, err = oras.Resolve(ctx, repo, artifact.GetReference(), oras.DefaultResolveOptions)
	require.NoError(t, err)
}
