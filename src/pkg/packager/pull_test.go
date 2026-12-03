// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/test/testutil"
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
			platform: &ocispec.Platform{OS: ocipackage.MultiOS, Architecture: v1alpha1.SkeletonArch},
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
