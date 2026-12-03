// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
)

// ErrBlobUploadUnavailable indicates that a supplied session is gone or the
// registry did not report an unambiguous offset. A caller may start a new upload.
var ErrBlobUploadUnavailable = errors.New("blob upload session unavailable")

const (
	// 8 MiB caps per-upload buffering without requiring a PATCH for every small read.
	blobUploadChunkSize = 8 << 20
	uploadIDHeader      = "Docker-Upload-UUID"
)

// BlobUploadSession is an open upload for one blob. Get one from
// [CreateBlobUpload] or [ResumeBlobUpload]. The destination must support
// Distribution-compatible chunked uploads; there is no fallback to a regular push.
//
// The caller must be the only writer to the session. Do not copy the handle or
// use it concurrently. Session URLs must stay on the repository's host and
// effective port and must not downgrade HTTPS to HTTP.
// Custom clients must not follow redirects or replay writes with unknown outcomes.
type BlobUploadSession struct {
	client          remote.Client
	reference       registry.Reference
	desc            ocispec.Descriptor
	id              string
	location        *url.URL
	offset          int64
	uploadAttempted bool
}

// CreateBlobUpload creates a Distribution upload session at offset zero without
// sending blob bytes. Use [BlobUploadSession.Upload] to send and commit the blob.
func CreateBlobUpload(ctx context.Context, repo *remote.Repository, desc ocispec.Descriptor) (*BlobUploadSession, error) {
	return openBlobUpload(ctx, repo, desc, "")
}

// ResumeBlobUpload opens the upload session identified by id for this blob and
// repository. The destination must accept an upload status request using only
// the saved session ID, without the original Location URL. If the session is
// unavailable, ResumeBlobUpload returns [ErrBlobUploadUnavailable] without
// starting a replacement. The caller must ensure no old write is active.
func ResumeBlobUpload(ctx context.Context, repo *remote.Repository, desc ocispec.Descriptor, id string) (*BlobUploadSession, error) {
	if !validBlobUploadID(id) {
		return nil, fmt.Errorf("invalid blob upload ID")
	}
	return openBlobUpload(ctx, repo, desc, id)
}

// TODO(https://github.com/oras-project/oras-go/issues/1793): Delegate upload
// creation and status lookup to ORAS once it exposes resumable sessions.
func openBlobUpload(ctx context.Context, repo *remote.Repository, desc ocispec.Descriptor, id string) (*BlobUploadSession, error) {
	if repo == nil || desc.Size < 0 || desc.Digest.Validate() != nil {
		return nil, fmt.Errorf("invalid blob upload arguments")
	}
	uploadCtx := auth.AppendRepositoryScope(ctx, repo.Reference, auth.ActionPull, auth.ActionPush)
	client := blobUploadClient(repo.Client)
	scheme := "https"
	if repo.PlainHTTP {
		scheme = "http"
	}
	start := &url.URL{Scheme: scheme, Host: repo.Reference.Registry, Path: "/v2/" + repo.Reference.Repository + "/blobs/uploads/"}
	var offset int64
	var headers http.Header
	base := start
	if id == "" {
		status, responseHeaders, err := uploadRequest(uploadCtx, client, http.MethodPost, start, nil, 0)
		if err != nil {
			return nil, err
		}
		if status != http.StatusAccepted {
			return nil, fmt.Errorf("start blob upload: HTTP %d", status)
		}
		headers = responseHeaders
		id = headers.Get(uploadIDHeader)
		if !validBlobUploadID(id) {
			return nil, fmt.Errorf("registry did not return a valid blob upload ID")
		}
	} else {
		// Distribution's status endpoint uses the ID and does not require signed write state.
		base = start.JoinPath(id)
		status, responseHeaders, err := uploadRequest(uploadCtx, client, http.MethodGet, base, nil, 0)
		if err != nil {
			return nil, err
		}
		switch status {
		case http.StatusNotFound:
			return nil, ErrBlobUploadUnavailable
		case http.StatusNoContent:
		default:
			return nil, fmt.Errorf("check blob upload: HTTP %d", status)
		}
		headers = responseHeaders
		if headers.Get(uploadIDHeader) != id {
			return nil, fmt.Errorf("registry returned a different blob upload ID")
		}
		// Some registries report 0-0 for both empty and one-byte sessions.
		if headers.Get("Range") == "0-0" {
			return nil, ErrBlobUploadUnavailable
		}
		offset, err = uploadOffset(headers.Get("Range"), desc.Size)
		if err != nil {
			return nil, err
		}
	}
	uploadURL, err := uploadLocation(base, headers.Get("Location"))
	if err != nil {
		return nil, err
	}
	return &BlobUploadSession{client: client, reference: repo.Reference, desc: desc, id: id, location: uploadURL, offset: offset}, nil
}

// ID returns the registry's stable upload ID. Save it to reopen the session.
func (s *BlobUploadSession) ID() string { return s.id }

// Offset returns the number of bytes acknowledged by the registry.
func (s *BlobUploadSession) Offset() int64 { return s.offset }

// Upload reads the unchanged blob from a reader positioned at [BlobUploadSession.Offset],
// sends its remaining bytes, and commits it. The caller closes the reader. Pass
// nil if all bytes have already been accepted and only the commit remains.
//
// The optional onProgress callback receives the registry's acknowledged offset
// after each chunk. A callback error stops the upload.
//
// Each handle allows one upload attempt. To retry a failed attempt, ensure the
// previous write is no longer active, then call [ResumeBlobUpload] with the same
// session ID. Position the reader at the new handle's [BlobUploadSession.Offset]:
// the registry may have accepted bytes whose acknowledgment was lost.
func (s *BlobUploadSession) Upload(ctx context.Context, reader io.Reader, onProgress func(int64) error) error {
	if s.location == nil || s.uploadAttempted {
		return fmt.Errorf("upload requires a newly opened blob session")
	}
	if reader == nil && s.offset < s.desc.Size {
		return fmt.Errorf("upload requires a reader for remaining bytes")
	}
	s.uploadAttempted = true
	ctx = auth.AppendRepositoryScope(ctx, s.reference, auth.ActionPull, auth.ActionPush)
	if s.offset < s.desc.Size {
		buf := make([]byte, min(blobUploadChunkSize, s.desc.Size-s.offset))
		for s.offset < s.desc.Size {
			chunk := buf[:min(int64(len(buf)), s.desc.Size-s.offset)]
			if _, err := io.ReadFull(reader, chunk); err != nil {
				return fmt.Errorf("read blob chunk at %d: %w", s.offset, err)
			}
			if err := s.uploadChunk(ctx, chunk); err != nil {
				return err
			}
			if onProgress != nil {
				if err := onProgress(s.offset); err != nil {
					return err
				}
			}
		}
	}
	return s.commitUpload(ctx)
}

// TODO(https://github.com/oras-project/oras-go/issues/1793): Delegate the chunk
// write and acknowledgment handling to the ORAS upload session.
func (s *BlobUploadSession) uploadChunk(ctx context.Context, chunk []byte) error {
	status, headers, err := uploadRequest(ctx, s.client, http.MethodPatch, s.location, chunk, s.offset)
	if err != nil {
		return err
	}
	if status != http.StatusAccepted {
		return fmt.Errorf("write blob chunk: HTTP %d", status)
	}
	next, err := uploadOffset(headers.Get("Range"), s.desc.Size)
	if err != nil || next != s.offset+int64(len(chunk)) {
		return fmt.Errorf("unexpected acknowledged upload range")
	}
	location, err := uploadLocation(s.location, headers.Get("Location"))
	if err != nil {
		return err
	}
	s.location, s.offset = location, next
	return nil
}

// TODO(https://github.com/oras-project/oras-go/issues/1793): Delegate the final
// commit by digest to the ORAS upload session.
func (s *BlobUploadSession) commitUpload(ctx context.Context) error {
	uploadURL := *s.location
	query, err := url.ParseQuery(uploadURL.RawQuery)
	if err != nil || query.Has("digest") {
		return fmt.Errorf("invalid blob upload finalization query")
	}
	if uploadURL.RawQuery != "" {
		uploadURL.RawQuery += "&"
	}
	uploadURL.RawQuery += "digest=" + url.QueryEscape(s.desc.Digest.String())
	status, _, err := uploadRequest(ctx, s.client, http.MethodPut, &uploadURL, nil, 0)
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return fmt.Errorf("finalize blob upload: HTTP %d", status)
	}
	return nil
}

func uploadLocation(base *url.URL, raw string) (*url.URL, error) {
	ref, err := url.Parse(raw)
	if err != nil || raw == "" {
		return nil, fmt.Errorf("invalid blob upload location")
	}
	u := base.ResolveReference(ref)
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	if !strings.EqualFold(u.Hostname(), base.Hostname()) || port(u) != port(base) || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("invalid blob upload location for repository")
	}
	if u.Scheme != base.Scheme && u.Scheme != "https" {
		return nil, fmt.Errorf("invalid blob upload location scheme")
	}
	// Preserve the repository's credential key, including an explicit :443 on upgrade.
	if u.Scheme == base.Scheme || (base.Port() == "443" && u.Port() == "") {
		u.Host = base.Host
	}
	return u, nil
}

func validBlobUploadID(id string) bool {
	// An ID is a single URL path segment, never a URL or an escaped path.
	return id != "" && id != "." && id != ".." && url.PathEscape(id) == id
}

// uploadOffset converts an inclusive upload Range (0-N) to the next write offset.
func uploadOffset(raw string, size int64) (int64, error) {
	end, ok := strings.CutPrefix(raw, "0-")
	n, err := strconv.ParseInt(end, 10, 64)
	if !ok || err != nil || n < 0 || n >= size || strconv.FormatInt(n, 10) != end {
		return 0, fmt.Errorf("invalid blob upload range")
	}
	return n + 1, nil
}

// blobUploadClient applies resumable-upload safeguards without changing the
// repository's client for other requests. Redirects are disabled so writes
// only use session URLs checked by uploadLocation. Custom client types must
// enforce the same redirect and replay rules themselves.
//
// TODO(https://github.com/oras-project/oras-go/issues/1793): Remove this adapter
// when ORAS can validate upload destinations and resume after an uncertain
// write from the registry-reported offset without blindly replaying it.
func blobUploadClient(client remote.Client) remote.Client {
	if client == nil {
		client = auth.DefaultClient
	}
	withoutRedirects := func(client *http.Client) *http.Client {
		if client == nil {
			client = http.DefaultClient
		}
		clone := *client
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		transport := clone.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		clone.Transport = uploadTransport{transport}
		return &clone
	}
	switch c := client.(type) {
	case *auth.Client:
		clone := *c
		clone.Client = withoutRedirects(c.Client)
		return &clone
	case *http.Client:
		return withoutRedirects(c)
	default:
		return client
	}
}

// uploadTransport blocks rewind-based write retries in ORAS's retry transport.
// It does not govern custom transports that replay requests independently.
type uploadTransport struct{ http.RoundTripper }

func (t uploadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet {
		// ORAS auth needs GetBody to resend after a 401. Clear it only on the
		// transport's copy: after a timeout the registry may already have
		// accepted the write, so recovery must check the session offset first.
		req = req.Clone(req.Context())
		req.GetBody = nil
	}
	return t.RoundTripper.RoundTrip(req)
}

// TODO(https://github.com/oras-project/oras-go/issues/1793): Remove uploadRequest
// once Zarf delegates resumable upload requests to ORAS.
func uploadRequest(ctx context.Context, client remote.Client, method string, location *url.URL, body []byte, offset int64) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, location.String(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, fmt.Errorf("build %s blob upload request", method)
	}
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Content-Range", fmt.Sprintf("%d-%d", offset, offset+int64(len(body))-1))
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		// Transport errors may include the signed session URL.
		return 0, nil, fmt.Errorf("%s blob upload transport failed", method)
	}
	if err := resp.Body.Close(); err != nil {
		logger.From(ctx).Debug("Failed to close blob upload response body", "method", method, "status", resp.StatusCode)
	}
	return resp.StatusCode, resp.Header, nil
}
