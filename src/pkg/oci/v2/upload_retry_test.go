// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry/handlers"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/filesystem"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestChunkedPushRecoversFromInterruptedPATCH(t *testing.T) {
	t.Parallel()

	data := []byte("0123456789")
	desc := content.NewDescriptorFromBytes(ocispec.MediaTypeImageLayer, data)
	for _, tt := range []struct {
		name       string
		interrupt  map[string]int64 // -1 loses the acknowledgment after storing the whole PATCH.
		rejectTail bool
		wantRanges []string
		wantProbes int
		wantError  string
	}{
		{
			name:       "whole chunk was accepted",
			interrupt:  map[string]int64{"0-3": -1},
			wantRanges: []string{"0-3", "4-7", "8-9"},
			wantProbes: 1,
		},
		{
			name:       "recover successive interruptions in the same chunk",
			interrupt:  map[string]int64{"0-3": 2, "2-3": 1},
			wantRanges: []string{"0-3", "2-3", "3-3", "4-7", "8-9"},
			wantProbes: 2,
		},
		{
			name:       "replay a later chunk when zero new bytes were stored",
			interrupt:  map[string]int64{"4-7": 0},
			wantRanges: []string{"0-3", "4-7", "4-7", "8-9"},
			wantProbes: 1,
		},
		{
			name:       "ambiguous first offset fails instead of skipping a byte",
			interrupt:  map[string]int64{"0-3": 0},
			wantRanges: []string{"0-3"},
			wantProbes: 1,
			wantError:  "unusable offset",
		},
		{
			name:       "authentication failure on the suffix does not replay the original PATCH",
			interrupt:  map[string]int64{"0-3": 2},
			rejectTail: true,
			wantRanges: []string{"0-3", "2-3"},
			wantProbes: 1,
			wantError:  "HTTP 401",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &configuration.Configuration{Storage: configuration.Storage{
				"filesystem":  {"rootdirectory": t.TempDir()},
				"maintenance": {"uploadpurging": map[any]any{"enabled": false}},
			}}
			cfg.HTTP.Secret = t.Name()
			cfg.Log.AccessLog.Disabled = true
			registry := handlers.NewApp(t.Context(), cfg)

			creds := credentials.Credential{Username: "user", Password: "password"}
			var probes atomic.Int32
			var mu sync.Mutex
			var ranges []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if user, password, ok := r.BasicAuth(); !ok || user != creds.Username || password != creds.Password {
					w.Header().Set("WWW-Authenticate", `Basic realm="test-registry"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				switch {
				case r.Method == http.MethodPatch:
					contentRange := r.Header.Get("Content-Range")
					mu.Lock()
					limit, interrupt := tt.interrupt[contentRange]
					for _, previous := range ranges {
						if previous == contentRange {
							interrupt = false
						}
					}
					ranges = append(ranges, contentRange)
					mu.Unlock()
					if tt.rejectTail && contentRange == "2-3" {
						w.Header().Set("WWW-Authenticate", `Basic realm="test-registry"`)
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					if interrupt {
						if limit >= 0 {
							r.Body = io.NopCloser(io.MultiReader(io.LimitReader(r.Body, limit), iotest.ErrReader(io.ErrUnexpectedEOF)))
						}
						rec := httptest.NewRecorder()
						registry.ServeHTTP(rec, r)
						if limit < 0 {
							assert.Equal(t, http.StatusAccepted, rec.Code)
						}
						panic(http.ErrAbortHandler)
					}
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/blobs/uploads/"):
					probes.Add(1)
				}
				registry.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)

			addr := strings.TrimPrefix(server.URL, "http://")
			policy := &retry.GenericPolicy{
				MaxRetry:  2,
				Retryable: retry.DefaultPredicate,
				Backoff:   func(int, *http.Response) time.Duration { return 0 },
			}
			destination, err := oci.NewRemote(t.Context(), testutil.OCIReference(t, addr, "uploads", "", ""), ocispec.Platform{},
				oci.WithPlainHTTP(true), oci.WithBlobUploadChunkSize(4), oci.WithRetryPolicy(policy),
				oci.WithCredentialFunc(credentials.StaticCredentialFunc(addr, creds)))
			require.NoError(t, err)

			// Expose only a streaming reader to the SDK. ORAS already buffers
			// the bytes that this retry needs, even without access to the source.
			err = destination.Repo().Push(t.Context(), desc, io.LimitReader(bytes.NewReader(data), int64(len(data))))
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
			} else {
				require.NoError(t, err)
				stored, err := content.FetchAll(t.Context(), destination.Repo(), desc)
				require.NoError(t, err)
				require.Equal(t, data, stored)
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, tt.wantRanges, ranges)
			require.EqualValues(t, tt.wantProbes, probes.Load())
		})
	}
}
