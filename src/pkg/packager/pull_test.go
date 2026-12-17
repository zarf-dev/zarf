// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

func TestPull(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	packagePath := filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		file, err := os.Open(packagePath)
		if err != nil {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer file.Close() //nolint:errcheck // best-effort cleanup in test handler
		//nolint:errcheck // ignore
		io.Copy(rw, file)
	}))
	t.Cleanup(func() {
		srv.Close()
	})

	dir := t.TempDir()
	packagePath, err := Pull(ctx, srv.URL, dir, PullOptions{
		SHASum:       "f9b15b1bc0f760a87bad68196b339a8ce8330e3a0241191a826a8962a88061f1",
		Architecture: "amd64",
	})
	require.NoError(t, err)

	packageData, err := os.ReadFile(packagePath)
	require.NoError(t, err)
	pulledPath := filepath.Join(dir, "zarf-package-test-amd64-0.0.1.tar.zst")
	pulledData, err := os.ReadFile(pulledPath)
	require.NoError(t, err)
	require.Equal(t, packageData, pulledData)
}

func TestLoadPackagePinsManifestWhenTagMoves(t *testing.T) {
	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	ref := testutil.OCIReference(t, address, "package", "stable", "")
	repo := testutil.NewRepo(t, address+"/"+ref.Repository())
	remoteOptions := defaultTestRemoteOptions()
	platform := zoci.PlatformForArch("amd64")
	publish := func(tag, archive string) (ocispec.Descriptor, ocispec.Descriptor, string) {
		t.Helper()
		pkg, err := layout.LoadFromTar(ctx, filepath.Join("testdata", "load-package", archive), layout.PackageLayoutOptions{})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })
		destination := testutil.OCIReference(t, ref.Registry(), ref.Repository(), tag, "")
		remote, err := zoci.NewRemote(ctx, destination, platform, zoci.RemoteClientOptions{RemoteOptions: remoteOptions})
		require.NoError(t, err)
		index, err := remote.PushPackage(ctx, pkg, zoci.PublishOptions{})
		require.NoError(t, err)
		manifest, err := pkg.Resolve(ctx, pkg.Digest())
		require.NoError(t, err)
		return manifest, index, pkg.Definition().Metadata.Name
	}
	first, firstIndex, firstName := publish(ref.Tag(), "compressed/zarf-package-test-amd64-0.0.1.tar.zst")
	_, nextIndex, _ := publish("next", "uncompressed/zarf-package-test-uncompressed-amd64-0.0.1.tar")
	require.NotEqual(t, firstIndex.Digest, nextIndex.Digest)
	remote, err := oci.NewRemote(ctx, ref, platform, oci.RemoteOptions{PlainHTTP: true})
	require.NoError(t, err)
	manifest, err := remote.FetchManifest(ctx, first)
	require.NoError(t, err)
	definition := spec.LocateLayer(manifest, layout.ZarfYAML)
	upstream := &url.URL{Scheme: "http", Host: address}

	for _, test := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "after resolving the index", method: http.MethodHead, path: "/v2/package/manifests/stable"},
		{name: "after fetching package metadata", method: http.MethodGet, path: "/v2/package/blobs/" + definition.Digest.String()},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, repo.Tag(ctx, firstIndex, ref.Tag()))
			proxy := httputil.NewSingleHostReverseProxy(upstream)
			var retag sync.Once
			proxy.ModifyResponse = func(response *http.Response) error {
				req := response.Request
				if response.StatusCode != http.StatusOK || req.Method != test.method || req.URL.Path != test.path {
					return nil
				}
				var err error
				retag.Do(func() { err = repo.Tag(req.Context(), nextIndex, ref.Tag()) })
				return err
			}
			server := httptest.NewServer(proxy)
			t.Cleanup(server.Close)
			pullRef := testutil.OCIReference(t, server.Listener.Addr().String(), ref.Repository(), ref.Tag(), ref.Digest())

			pulled, err := LoadPackage(ctx, "oci://"+pullRef.String(), LoadOptions{
				Architecture:  "amd64",
				CachePath:     t.TempDir(),
				RemoteOptions: remoteOptions,
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pulled.Cleanup()) })
			current, err := repo.Resolve(ctx, ref.Tag())
			require.NoError(t, err)
			require.Equal(t, nextIndex.Digest, current.Digest)
			require.Equal(t, firstName, pulled.Definition().Metadata.Name)
			require.Equal(t, first.Digest.String(), pulled.Digest())
		})
	}
}

func TestLoadPackageRejectsMalformedOCIManifest(t *testing.T) {
	t.Parallel()

	const config = `"config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2}`
	for _, test := range []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "null manifest", body: `null`, wantErr: "null"},
		{
			name:    "missing layer digest",
			body:    `{"schemaVersion":2,` + config + `,"layers":[{"mediaType":"application/octet-stream","size":1}]}`,
			wantErr: "layer 0: invalid digest",
		},
		{
			name:    "missing layers array",
			body:    `{"schemaVersion":2,` + config + `}`,
			wantErr: "layers must be an array",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			digestHeader := digest.FromString(test.body).String()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, "/v2/package/manifests/") {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
				w.Header().Set("Docker-Content-Digest", digestHeader)
				http.ServeContent(w, r, "manifest", time.Time{}, strings.NewReader(test.body))
			}))
			t.Cleanup(server.Close)

			_, err := LoadPackage(testutil.TestContext(t), "oci://"+server.Listener.Addr().String()+"/package:stable", LoadOptions{
				Architecture:  "amd64",
				CachePath:     t.TempDir(),
				RemoteOptions: types.RemoteOptions{InsecureSkipTLSVerify: true},
			})
			require.ErrorContains(t, err, test.wantErr)
			require.ErrorContains(t, err, digestHeader)
		})
	}
}

func TestPullUncompressed(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	packagePath := filepath.Join("testdata", "load-package", "uncompressed", "zarf-package-test-uncompressed-amd64-0.0.1.tar")
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		file, err := os.Open(packagePath)
		if err != nil {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer file.Close() //nolint:errcheck // best-effort cleanup in test handler
		//nolint:errcheck // ignore
		io.Copy(rw, file)
	}))
	t.Cleanup(func() {
		srv.Close()
	})

	dir := t.TempDir()
	packagePath, err := Pull(ctx, srv.URL, dir, PullOptions{
		SHASum:       "a118a4d306acc5dd4eab2c161e78fa3dfd1e08ae1e1794a4393be98c79257f5c",
		Architecture: "amd64",
	})
	require.NoError(t, err)

	packageData, err := os.ReadFile(packagePath)
	require.NoError(t, err)
	pulledPath := filepath.Join(dir, "zarf-package-test-uncompressed-amd64-0.0.1.tar")
	pulledData, err := os.ReadFile(pulledPath)
	require.NoError(t, err)
	require.Equal(t, packageData, pulledData)
}

func TestPullUnsupported(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	packagePath := filepath.Join("testdata", "load-package", "uncompressed", "zarf.yaml")
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		file, err := os.Open(packagePath)
		if err != nil {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer file.Close() //nolint:errcheck // best-effort cleanup in test handler
		//nolint:errcheck // ignore
		io.Copy(rw, file)
	}))
	t.Cleanup(func() {
		srv.Close()
	})

	dir := t.TempDir()
	_, err := Pull(ctx, srv.URL, dir, PullOptions{
		SHASum:       "6e9dccce07ba9d3c45b7c872fae863c5415d296fd5e2fb72a2583530aa750ccd",
		Architecture: "amd64",
	})
	require.ErrorContains(t, err, "unsupported archive format:")
}

func TestPullZstdWithSkippableFrame(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	packageData, err := os.ReadFile(filepath.Join("testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst"))
	require.NoError(t, err)

	payload := append([]byte{0x50, 0x2a, 0x4d, 0x18, 0x00, 0x00, 0x00, 0x00}, packageData...)
	shasum := sha256.Sum256(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		//nolint:errcheck // ignore
		rw.Write(payload)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	pulledPath, err := Pull(ctx, srv.URL, dir, PullOptions{
		SHASum:       hex.EncodeToString(shasum[:]),
		Architecture: "amd64",
	})
	require.NoError(t, err)

	expectedPath := filepath.Join(dir, "zarf-package-test-amd64-0.0.1.tar.zst")
	require.Equal(t, expectedPath, pulledPath)
	require.FileExists(t, pulledPath)
}

func TestSupportsFiltering(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		platform *ocispec.Platform
		expected bool
	}{
		{
			name:     "nil platform",
			platform: nil,
			expected: false,
		},
		{
			name:     "skeleton platform",
			platform: &ocispec.Platform{OS: zoci.MultiOS, Architecture: v1alpha1.SkeletonArch},
			expected: false,
		},
		{
			name:     "linux platform",
			platform: &ocispec.Platform{OS: "linux", Architecture: "amd64"},
			expected: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := supportsFiltering(tt.platform)
			require.Equal(t, tt.expected, result)
		})
	}
}
