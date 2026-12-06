// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package utils provides generic utility functions.
package utils

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/internal/checksum"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestParseChecksum(t *testing.T) {
	t.Parallel()

	adr := "https://raw.githubusercontent.com/zarf-dev/zarf/main/.adr-dir"
	sum := "930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3"

	tests := []struct {
		name        string
		url         string
		expectedURI string
		expectedSum string
	}{
		{
			name:        "url with checksum",
			url:         adr + "@" + sum,
			expectedURI: adr,
			expectedSum: sum,
		},
		{
			name:        "url with query parameters and checksum",
			url:         adr + "?foo=bar@" + sum,
			expectedURI: adr + "?foo=bar",
			expectedSum: sum,
		},
		{
			name:        "url with auth but without checksum",
			url:         "https://user:pass@hello.world?foo=bar",
			expectedURI: "https://user:pass@hello.world?foo=bar",
			expectedSum: "",
		},
		{
			name:        "url with auth and checksum",
			url:         "https://user:pass@hello.world?foo=bar@" + sum,
			expectedURI: "https://user:pass@hello.world?foo=bar",
			expectedSum: sum,
		},
		{
			name:        "@ in path without checksum",
			url:         "https://unpkg.com/some-pkg@1.2.3/dist/manifest.yaml",
			expectedURI: "https://unpkg.com/some-pkg@1.2.3/dist/manifest.yaml",
			expectedSum: "",
		},
		{
			name:        "@ in path with checksum",
			url:         "https://unpkg.com/some-pkg@1.2.3/dist/manifest.yaml@" + sum,
			expectedURI: "https://unpkg.com/some-pkg@1.2.3/dist/manifest.yaml",
			expectedSum: sum,
		},
		{
			name:        "@ as a path segment without checksum",
			url:         "https://proxy.golang.org/github.com/foo/bar/@v/v1.0.0.zip",
			expectedURI: "https://proxy.golang.org/github.com/foo/bar/@v/v1.0.0.zip",
			expectedSum: "",
		},
		{
			name:        "@ as a path segment with checksum",
			url:         "https://proxy.golang.org/github.com/foo/bar/@v/v1.0.0.zip@" + sum,
			expectedURI: "https://proxy.golang.org/github.com/foo/bar/@v/v1.0.0.zip",
			expectedSum: sum,
		},
		{
			name:        "multiple @ in path without checksum",
			url:         "https://cdn.jsdelivr.net/combine/npm/a@1.0.0/a.yaml,npm/b@2.0.0/b.yaml",
			expectedURI: "https://cdn.jsdelivr.net/combine/npm/a@1.0.0/a.yaml,npm/b@2.0.0/b.yaml",
			expectedSum: "",
		},
		{
			name:        "@ in path before query parameters without checksum",
			url:         "https://cdn.jsdelivr.net/gh/org/repo@v2.0.0?raw=true",
			expectedURI: "https://cdn.jsdelivr.net/gh/org/repo@v2.0.0?raw=true",
			expectedSum: "",
		},
		{
			name:        "@ in path before query parameters with checksum",
			url:         "https://cdn.jsdelivr.net/gh/org/repo@v2.0.0/app.yaml?raw=true@" + sum,
			expectedURI: "https://cdn.jsdelivr.net/gh/org/repo@v2.0.0/app.yaml?raw=true",
			expectedSum: sum,
		},
		{
			name:        "@ in path before fragment without checksum",
			url:         "https://example.com/pkg@1.0.0#section",
			expectedURI: "https://example.com/pkg@1.0.0#section",
			expectedSum: "",
		},
		{
			name:        "auth and @ in path without checksum",
			url:         "https://user:pass@example.com/pkg@1.0.0/file.yaml",
			expectedURI: "https://user:pass@example.com/pkg@1.0.0/file.yaml",
			expectedSum: "",
		},
		{
			name:        "auth and @ in path with checksum",
			url:         "https://user:pass@example.com/pkg@1.0.0/file.yaml@" + sum,
			expectedURI: "https://user:pass@example.com/pkg@1.0.0/file.yaml",
			expectedSum: sum,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			uri, checksum, err := parseChecksum(tt.url)
			require.NoError(t, err)
			require.Equal(t, tt.expectedURI, uri)
			require.Equal(t, tt.expectedSum, checksum)
		})
	}
}

func TestDownloadToFile(t *testing.T) {
	t.Parallel()

	// TODO: Explore replacing client transport instead of spinning up  http server.
	files := map[string]string{
		"README.md": "Hello World\n",
		".adr-dir":  "adr\n",
	}
	// Files served only at their full path, to check that an "@" in the path is requested as written.
	pathFiles := map[string]string{
		"/some-pkg@1.2.3/dist/manifest.yaml": "adr\n",
		"/foo/bar/@v/v1.0.0.zip":             "adr\n",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		content, ok := pathFiles[req.URL.Path]
		if !ok {
			_, fileName := path.Split(req.URL.Path)
			content, ok = files[fileName]
		}
		if !ok {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		//nolint:errcheck // ignore
		rw.Write([]byte(content))
	}))
	t.Cleanup(func() { srv.Close() })

	tests := []struct {
		name        string
		fileName    string
		queryParams string
		shasum      string
		expectedErr string
	}{
		{
			name:     "existing file",
			fileName: "README.md",
		},
		{
			name:        "non existing file",
			fileName:    "README.md.bad",
			expectedErr: "bad HTTP status: 404 Not Found",
		},
		{
			name:     "existing file with shasum",
			fileName: ".adr-dir",
			shasum:   "930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3",
		},
		{
			name:        "existing file with wrong shasum",
			fileName:    ".adr-dir",
			shasum:      "badsha",
			expectedErr: "expected badsha, got 930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3",
		},
		{
			name:        "existing file with shasum and query parameters",
			fileName:    ".adr-dir",
			queryParams: "foo=bar",
			shasum:      "930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3",
		},
		{
			name:     "@ in path without shasum",
			fileName: "some-pkg@1.2.3/dist/manifest.yaml",
		},
		{
			name:     "@ in path with shasum",
			fileName: "some-pkg@1.2.3/dist/manifest.yaml",
			shasum:   "930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3",
		},
		{
			name:        "@ in path with wrong shasum",
			fileName:    "some-pkg@1.2.3/dist/manifest.yaml",
			shasum:      "badsha",
			expectedErr: "expected badsha, got 930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3",
		},
		{
			name:     "@ as a path segment without shasum",
			fileName: "foo/bar/@v/v1.0.0.zip",
		},
		{
			name:        "@ in path with query parameters and shasum",
			fileName:    "some-pkg@1.2.3/dist/manifest.yaml",
			queryParams: "foo=bar",
			shasum:      "930f4d5a191812e57b39bd60fca789ace07ec5acd36d63e1047604c8bdf998a3",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := fmt.Sprintf("%s/%s", srv.URL, tt.fileName)
			if tt.queryParams != "" {
				src = strings.Join([]string{src, tt.queryParams}, "?")
			}
			if tt.shasum != "" {
				src = strings.Join([]string{src, tt.shasum}, "@")
			}
			dst := filepath.Join(t.TempDir(), tt.fileName)
			err := DownloadToFile(testutil.TestContext(t), src, dst)
			if tt.expectedErr != "" {
				require.ErrorContains(t, err, tt.expectedErr)
				return
			}
			require.NoError(t, err)
			require.FileExists(t, dst)
			if tt.shasum == "" {
				return
			}
			check, err := checksum.GetSHA256OfFile(dst)
			require.NoError(t, err)
			require.Equal(t, tt.shasum, check)
		})
	}
}
