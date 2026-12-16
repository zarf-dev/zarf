// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package images provides functions for building and pushing images.
package images

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/registry"
	orasRemote "oras.land/oras-go/v2/registry/remote"
)

func TestPush(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name            string
		SourceDirectory string
		imageNames      []string
		namespace       string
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
				PlainHTTP: true,
			}
			err := Push(ctx, imageList, sourceDirectory, regInfo, opts)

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

func TestPushLogsBatchPositions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS("testdata/oras-oci-layout/images")))
	address := testutil.SetupInMemoryRegistryDynamic(t.Context(), t)
	first, err := transform.ParseImageRef("local-test:1.0.0")
	require.NoError(t, err)
	second, err := transform.ParseImageRef("localhost:9999/local-test:1.0.0")
	require.NoError(t, err)

	var output bytes.Buffer
	l, err := logger.NewWithOptions(logger.WithFormat(logger.FormatJSON), logger.WithDestination(&output))
	require.NoError(t, err)
	ctx := logger.WithContext(t.Context(), l)
	require.NoError(t, Push(ctx, []transform.Image{first, first, second}, dir, state.RegistryInfo{Address: address},
		PushOptions{PlainHTTP: true, NoChecksum: true}))

	positions := map[string]string{}
	for _, line := range bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n")) {
		var entry struct {
			Event    string
			Image    string
			Progress string
		}
		require.NoError(t, json.Unmarshal(line, &entry))
		if entry.Event == string(logger.Progress) && entry.Progress != "" {
			positions[entry.Image] = entry.Progress
		}
	}
	require.Equal(t, map[string]string{first.Reference: "1/2", second.Reference: "2/2"}, positions)
}

func verifyImageExists(ctx context.Context, t *testing.T, ref string) {
	repo := &orasRemote.Repository{}
	var err error
	repo.Reference, err = registry.ParseReference(ref)
	require.NoError(t, err)
	repo.PlainHTTP = true
	_, err = oras.Resolve(ctx, repo, ref, oras.DefaultResolveOptions)
	require.NoError(t, err)
}
