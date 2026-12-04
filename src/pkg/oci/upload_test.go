// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry/handlers"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/filesystem"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"
)

func TestResumableUploadSurvivesRegistryHandlerRestart(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	newRegistry := func(secret string) http.Handler {
		cfg := &configuration.Configuration{Storage: configuration.Storage{
			"filesystem":  {"rootdirectory": root},
			"maintenance": {"uploadpurging": map[any]any{"enabled": false}},
		}}
		cfg.HTTP.Secret = secret
		return handlers.NewApp(ctx, cfg)
	}
	backend := newRegistry("initial test secret")
	var mu sync.RWMutex
	var sessions, patches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			sessions.Add(1)
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/blobs/uploads/") && r.URL.RawQuery != "" {
			t.Error("resume sent signed write state instead of only the upload ID")
		}
		mu.RLock()
		defer mu.RUnlock()
		if r.Method == http.MethodPatch && patches.Add(1) == 1 {
			response := httptest.NewRecorder()
			backend.ServeHTTP(response, r)
			if response.Code == http.StatusAccepted {
				// The registry stored the chunk, but the client never sees the 202.
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(response.Code)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	repo, err := remote.NewRepository(strings.TrimPrefix(server.URL, "http://") + "/test/package")
	require.NoError(t, err)
	repo.PlainHTTP = true
	repo.Client = server.Client()
	data := bytes.Repeat([]byte("ab"), 8<<20)
	desc := content.NewDescriptorFromBytes("application/octet-stream", data)
	session, err := CreateBlobUpload(ctx, repo, desc)
	require.NoError(t, err)
	uploadID := session.ID()
	require.NotEmpty(t, uploadID)
	var accepted int64
	interrupted := errors.New("interrupted before saving acknowledged chunk")
	for attempt, secret := range []string{"second test secret", "third test secret"} {
		require.Equal(t, accepted, session.Offset())
		err := session.Upload(ctx, bytes.NewReader(data[session.Offset():]), func(offset int64) error {
			require.Greater(t, offset, accepted)
			accepted = offset
			return interrupted
		})
		if attempt == 0 {
			require.ErrorContains(t, err, "PATCH blob upload transport failed")
			require.Zero(t, accepted, "the lost response must not acknowledge progress")
			require.EqualValues(t, 1, patches.Load(), "the unacknowledged PATCH must not be replayed")
			accepted = blobUploadChunkSize
		} else {
			require.ErrorIs(t, err, interrupted)
		}
		mu.Lock()
		backend = newRegistry(secret)
		mu.Unlock()
		session, err = ResumeBlobUpload(ctx, repo, desc, uploadID)
		require.NoError(t, err)
		require.Equal(t, uploadID, session.ID())
		require.Equal(t, accepted, session.Offset())
	}
	// The last chunk was accepted too: resume must finalize without reading.
	require.Equal(t, desc.Size, session.Offset())
	require.NoError(t, session.Upload(ctx, nil, nil))
	require.EqualValues(t, 1, sessions.Load())
	stored, err := content.FetchAll(ctx, repo.Blobs(), desc)
	require.NoError(t, err)
	require.Equal(t, data, stored)
}

func TestResumeBlobUploadLeavesUnavailableSessionToCaller(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v2/test/blob/blobs/uploads/gone" || r.URL.RawQuery != "" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	repo, err := remote.NewRepository(strings.TrimPrefix(server.URL, "http://") + "/test/blob")
	require.NoError(t, err)
	repo.PlainHTTP = true
	desc := content.NewDescriptorFromBytes("application/octet-stream", []byte("blob"))
	_, err = ResumeBlobUpload(t.Context(), repo, desc, "gone")
	require.ErrorIs(t, err, ErrBlobUploadUnavailable)
}

func TestBlobUploadSessionDoesNotFollowWriteRedirect(t *testing.T) {
	data := []byte("blob")
	desc := content.NewDescriptorFromBytes("application/octet-stream", data)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.Header().Set("Docker-Upload-UUID", "new")
			w.Header().Set("Location", "/sessions/new?state=opaque")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPatch && r.URL.Path == "/sessions/new" && r.URL.RawQuery == "state=opaque":
			w.Header().Set("Location", "/unexpected")
			w.WriteHeader(http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	repo, err := remote.NewRepository(strings.TrimPrefix(server.URL, "http://") + "/test/blob")
	require.NoError(t, err)
	repo.PlainHTTP, repo.Client = true, server.Client()
	session, err := CreateBlobUpload(t.Context(), repo, desc)
	require.NoError(t, err)
	require.Error(t, session.Upload(t.Context(), bytes.NewReader(data), nil))
}

func TestUploadLocationSchemeChanges(t *testing.T) {
	for _, tt := range []struct {
		name, base, location string
		want                 string
		wantErr              bool
	}{
		{name: "preserves the credential host on HTTPS upgrade", base: "http://registry.example:443", location: "https://registry.example/uploads/id?state=opaque", want: "https://registry.example:443/uploads/id?state=opaque"},
		{name: "preserves the explicit port on upgrade", base: "http://registry.example", location: "https://registry.example:80/uploads/id", want: "https://registry.example:80/uploads/id"},
		{name: "rejects HTTPS downgrade", base: "https://registry.example", location: "http://registry.example:443/uploads/id", wantErr: true},
		{name: "rejects upgrade to another port", base: "http://registry.example", location: "https://registry.example/uploads/id", wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base, err := url.Parse(tt.base)
			require.NoError(t, err)
			location, err := uploadLocation(base, tt.location)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, location.String())
		})
	}
}
