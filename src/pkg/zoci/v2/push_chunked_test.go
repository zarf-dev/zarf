// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/oras-project/oras-go/v3"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

// testChunkSize is small enough that the package's image layer needs several chunks.
const testChunkSize = 64

// patchRecorder proxies a registry and records the body size of each blob upload PATCH.
type patchRecorder struct {
	mu    sync.Mutex
	sizes []int64
}

func newChunkRecordingRegistry(t *testing.T, upstream string) (string, *patchRecorder) {
	t.Helper()
	recorder := &patchRecorder{}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: upstream})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/blobs/uploads/") {
			recorder.mu.Lock()
			recorder.sizes = append(recorder.sizes, r.ContentLength)
			recorder.mu.Unlock()
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://"), recorder
}

func (p *patchRecorder) requireChunked(t *testing.T, maxChunkSize int64) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.NotEmpty(t, p.sizes, "expected blobs larger than the chunk size to be uploaded in chunks")
	for _, size := range p.sizes {
		require.Positive(t, size)
		require.LessOrEqual(t, size, maxChunkSize)
	}
}

func TestPushPackage_MaxChunkSize(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	pkg := buildVirtualPackage(ctx, t)
	pkgLayout, err := layout.LoadFromTar(ctx, pkg.packagePath, layout.PackageLayoutOptions{Filter: filters.Empty()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	address, recorder := newChunkRecordingRegistry(t, testutil.SetupInMemoryRegistryDynamic(ctx, t))
	definition := pkgLayout.Definition()
	destination := testutil.OCIReference(t, address, definition.Metadata.Name, definition.Metadata.Version, "")
	remote, err := zoci.NewRemote(ctx, destination, zoci.PlatformForArch(definition.Build.Architecture), zoci.RemoteClientOptions{
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
		MaxChunkSize:  testChunkSize,
	})
	require.NoError(t, err)

	desc, err := remote.PushPackage(ctx, pkgLayout, zoci.PublishOptions{Retries: 1})
	require.NoError(t, err)
	require.Equal(t, pkgLayout.Digest(), desc.Digest.String(), "chunked uploads must not change the package manifest")
	recorder.requireChunked(t, testChunkSize)

	repo := testutil.NewRepo(t, address+"/"+definition.Metadata.Name)
	_, report, err := oras.Verify(ctx, repo, definition.Metadata.Version, oras.DefaultVerifyOptions)
	require.NoError(t, err)
	require.Empty(t, report.Failed)
}

func TestCopyPackage_MaxChunkSize(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	pkg := buildVirtualPackage(ctx, t)
	source, _ := publishPackage(ctx, t, pkg.packagePath, pkg.registryAddr)
	sourceRoot, err := source.ResolveRoot(ctx)
	require.NoError(t, err)

	address, recorder := newChunkRecordingRegistry(t, testutil.SetupInMemoryRegistryDynamic(ctx, t))
	sourceRef := source.Reference()
	destinationRef := testutil.OCIReference(t, address, sourceRef.Repository(), sourceRef.Tag(), "")
	destination, err := zoci.NewRemote(ctx, destinationRef, zoci.PlatformForArch("amd64"), zoci.RemoteClientOptions{
		RemoteOptions: types.RemoteOptions{PlainHTTP: true},
		MaxChunkSize:  testChunkSize,
	})
	require.NoError(t, err)

	require.NoError(t, zoci.CopyPackage(ctx, source, destination, zoci.PublishOptions{Retries: 1}))
	recorder.requireChunked(t, testChunkSize)

	destinationRoot, err := destination.ResolveRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, sourceRoot.Digest, destinationRoot.Digest, "chunked uploads must not change the package manifest")
	repo := testutil.NewRepo(t, address+"/"+sourceRef.Repository())
	_, report, err := oras.Verify(ctx, repo, sourceRef.Tag(), oras.DefaultVerifyOptions)
	require.NoError(t, err)
	require.Empty(t, report.Failed)
}

func TestCopyPackage_RejectsMaxLayerSize(t *testing.T) {
	t.Parallel()
	err := zoci.CopyPackage(t.Context(), nil, nil, zoci.PublishOptions{MaxLayerSizeMB: 1})
	require.ErrorContains(t, err, "max layer size is not supported when copying between registries")
}
