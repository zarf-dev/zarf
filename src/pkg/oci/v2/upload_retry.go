// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// NewChunkRetryTransport wraps transport to recover interrupted OCI upload
// chunks using the registry's reported offset. If transport is an ORAS retry
// transport, chunk recovery uses its retry policy.
func NewChunkRetryTransport(transport http.RoundTripper) http.RoundTripper {
	return chunkRetryTransport{transport: cmp.Or(transport, http.DefaultTransport)}
}

type chunkRetryTransport struct {
	transport http.RoundTripper
}

func (t chunkRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start, end, ok := chunkBounds(req)
	if !ok {
		return t.transport.RoundTrip(req)
	}

	policy := retry.DefaultPolicy
	base := t.transport
	if transport, ok := t.transport.(*retry.Transport); ok {
		// Check the registry's offset before replaying a buffered PATCH body.
		base = cmp.Or(transport.Base, http.DefaultTransport)
		if transport.Policy != nil {
			policy = transport.Policy()
		}
	}
	current := req
	confirmed := start
	resp, bodyClosed, err := sendChunk(base, current)
	for attempt := 0; retryableChunkFailure(resp, err); attempt++ {
		ctx := req.Context()
		if ctx.Err() != nil {
			closeChunkResponse(ctx, resp)
			return nil, ctx.Err()
		}
		retryErr := err
		if errors.Is(err, io.EOF) || errors.Is(err, syscall.EPIPE) {
			retryErr = errors.Join(err, io.ErrUnexpectedEOF)
		}
		delay, policyErr := policy.Retry(attempt, resp, retryErr)
		if policyErr != nil {
			closeChunkResponse(ctx, resp)
			return nil, policyErr
		}
		if delay < 0 {
			break
		}
		closeChunkResponse(ctx, resp)
		if err := waitForChunkRetry(ctx, bodyClosed, delay); err != nil {
			return nil, err
		}

		status, location, offset, statusErr := t.getChunkStatus(current)
		if statusErr != nil {
			return nil, statusErr
		}
		// Distribution can use 0-0 for an empty upload as well as for one
		// accepted byte. A prior acknowledged chunk disambiguates the latter.
		if offset < confirmed || offset > end || (offset == 1 && confirmed == 0) {
			return nil, fmt.Errorf("registry reported an unusable offset %d for upload chunk [%d, %d)", offset, confirmed, end)
		}
		if offset == end {
			// The server stored the whole chunk and only its response was lost.
			status.StatusCode = http.StatusAccepted
			status.Status = "202 Accepted"
			status.Header.Set("Location", location.String())
			return status, nil
		}

		current, err = remainingChunk(req, location, offset, start, end)
		if err != nil {
			return nil, err
		}
		// Any later status check must account for bytes already confirmed in
		// this attempt, even if the server loses the next acknowledgment.
		confirmed = offset
		resp, bodyClosed, err = sendChunk(base, current)
	}
	// A challenge or redirect on the recovered suffix must not make the
	// auth client or net/http replay the original, full chunk.
	if current != req && resp != nil && resp.StatusCode != http.StatusAccepted {
		closeChunkResponse(req.Context(), resp)
		return nil, fmt.Errorf("registry rejected the resumed upload chunk: HTTP %d", resp.StatusCode)
	}
	return resp, err
}

// sendChunk bypasses generic request retries but leaves the original request
// replayable for the auth client above this transport.
func sendChunk(base http.RoundTripper, req *http.Request) (*http.Response, <-chan struct{}, error) {
	attempt := req.Clone(req.Context())
	body := &chunkAttemptBody{ReadCloser: req.Body, closed: make(chan struct{})}
	attempt.Body = body
	attempt.GetBody = nil
	resp, err := base.RoundTrip(attempt)
	if resp != nil && resp.Request == nil {
		resp.Request = attempt
	}
	return resp, body.closed, err
}

type chunkAttemptBody struct {
	io.ReadCloser
	once   sync.Once
	closed chan struct{}
}

func (b *chunkAttemptBody) Close() error {
	var err error
	b.once.Do(func() {
		err = b.ReadCloser.Close()
		close(b.closed)
	})
	return err
}

func waitForChunkRetry(ctx context.Context, bodyClosed <-chan struct{}, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	// RoundTrip may finish before the transport releases the request body.
	// Wait before asking ORAS for another reader over the same chunk buffer.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-bodyClosed:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func (t chunkRetryTransport) getChunkStatus(current *http.Request) (*http.Response, *url.URL, int64, error) {
	req := current.Clone(current.Context())
	req.Method = http.MethodGet
	req.Body, req.GetBody, req.ContentLength = nil, nil, 0
	req.TransferEncoding = nil
	req.Header.Del("Content-Range")
	req.Header.Del("Content-Length")
	req.Header.Del("Content-Type")
	req.Header.Del("Expect")
	resp, err := t.transport.RoundTrip(req)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("check blob upload status: %w", err)
	}
	closeChunkResponse(req.Context(), resp)
	if resp.StatusCode != http.StatusNoContent {
		return nil, nil, 0, fmt.Errorf("check blob upload status: HTTP %d", resp.StatusCode)
	}
	ref, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.Header.Get("Location") == "" {
		return nil, nil, 0, fmt.Errorf("registry did not report a valid upload location")
	}
	location := req.URL.ResolveReference(ref)
	// Keep the original authorization scoped to the upload origin. The next
	// PATCH uses the refreshed signed query and may use a different path.
	if location.User != nil || location.Fragment != "" || !sameChunkOrigin(req.URL, location) {
		return nil, nil, 0, fmt.Errorf("upload status location must stay on the upload origin")
	}
	resp.Request, resp.Body = req, http.NoBody

	start, offset, ok := parseChunkRange(strings.TrimPrefix(resp.Header.Get("Range"), "bytes="))
	if !ok || start != 0 {
		return nil, nil, 0, fmt.Errorf("registry did not report a valid upload offset")
	}
	return resp, location, offset, nil
}

func remainingChunk(original *http.Request, location *url.URL, offset, start, end int64) (*http.Request, error) {
	body, err := original.GetBody()
	if err != nil {
		return nil, fmt.Errorf("reopen buffered upload chunk: %w", err)
	}
	if _, err := io.CopyN(io.Discard, body, offset-start); err != nil {
		return nil, errors.Join(fmt.Errorf("position buffered upload chunk: %w", err), body.Close())
	}
	req := original.Clone(original.Context())
	req.URL = location
	req.Body, req.ContentLength = body, end-offset
	req.Header.Set("Content-Range", fmt.Sprintf("%d-%d", offset, end-1))
	return req, nil
}

func chunkBounds(req *http.Request) (start, end int64, ok bool) {
	if req.Method != http.MethodPatch || req.Header.Get("Content-Type") != "application/octet-stream" ||
		req.GetBody == nil || req.Body == nil || req.ContentLength <= 0 {
		return 0, 0, false
	}
	start, end, ok = parseChunkRange(req.Header.Get("Content-Range"))
	return start, end, ok && end-start == req.ContentLength
}

// parseChunkRange converts the HTTP inclusive range to half-open bounds.
func parseChunkRange(value string) (start, end int64, ok bool) {
	first, last, ok := strings.Cut(value, "-")
	if !ok {
		return 0, 0, false
	}
	start, startErr := strconv.ParseInt(first, 10, 64)
	end, endErr := strconv.ParseInt(last, 10, 64)
	if startErr != nil || endErr != nil || start < 0 || end < start || end == math.MaxInt64 ||
		strconv.FormatInt(start, 10) != first || strconv.FormatInt(end, 10) != last {
		return 0, 0, false
	}
	return start, end + 1, true
}

func sameChunkOrigin(a, b *url.URL) bool {
	if a.Scheme != b.Scheme || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	defaultPort := "80"
	if a.Scheme == "https" {
		defaultPort = "443"
	}
	return cmp.Or(a.Port(), defaultPort) == cmp.Or(b.Port(), defaultPort)
}

func retryableChunkFailure(resp *http.Response, err error) bool {
	if err != nil {
		var netErr net.Error
		return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
	}
	switch resp.StatusCode {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusRequestedRangeNotSatisfiable:
		return true
	case http.StatusNotImplemented:
		return false
	default:
		return resp.StatusCode >= http.StatusInternalServerError
	}
}

func closeChunkResponse(ctx context.Context, resp *http.Response) {
	if resp != nil {
		if err := resp.Body.Close(); err != nil {
			logger.From(ctx).DebugContext(ctx, "failed to close blob upload response", "error", err)
		}
	}
}
