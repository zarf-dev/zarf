// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/registry"
	"github.com/zarf-dev/zarf/src/internal/format"
)

// Report defines a function to log progress
type Report func(bytesRead, totalBytes int64)

// WithCopyProgress runs a copy operation with a target that reports transfer progress.
// The total must be non-negative. A nil report uses the target directly.
// Reporting stops before it returns.
func WithCopyProgress(ctx context.Context, target oras.Target, totalBytes int64, report Report, run func(oras.Target) error) error {
	if totalBytes < 0 {
		return fmt.Errorf("invalid transfer size %d: total bytes cannot be negative", totalBytes)
	}
	if report == nil {
		return run(target)
	}
	tracked := NewTrackedTarget(target, totalBytes, report)
	tracked.StartReporting(ctx)
	defer tracked.StopReporting()
	return run(tracked.CopyTarget())
}

// DefaultReport returns a default report function
func DefaultReport(l *slog.Logger, msg string, name string) Report {
	return func(bytesRead, totalBytes int64) {
		if totalBytes <= 0 {
			return
		}
		percentComplete := float64(bytesRead) / float64(totalBytes) * 100
		remaining := float64(totalBytes) - float64(bytesRead)
		l.Info(msg, "name", name, "complete", fmt.Sprintf("%.1f%%", percentComplete), "remaining", format.ByteFormat(remaining, 2))
	}
}

const defaultProgressInterval = 5 * time.Second

type trackedReader struct {
	reader io.Reader
	closer io.Closer
	count  func(int64)
}

func (r *trackedReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.count(int64(n))
	}
	return n, err
}

func (r *trackedReader) WriteTo(w io.Writer) (int64, error) {
	writerTo, ok := r.reader.(io.WriterTo)
	if !ok {
		return io.Copy(w, struct{ io.Reader }{r})
	}
	n, err := writerTo.WriteTo(w)
	if n > 0 {
		r.count(n)
	}
	return n, err
}

func (r *trackedReader) Close() error {
	if r.closer != nil {
		return r.closer.Close()
	}
	return nil
}

type trackedReadSeeker struct {
	*trackedReader
	seeker    io.Seeker
	bytesRead *atomic.Int64

	mu       sync.Mutex
	offset   int64
	furthest atomic.Int64
}

func (r *trackedReadSeeker) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trackedReader.Read(p)
}

func (r *trackedReadSeeker) WriteTo(w io.Writer) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trackedReader.WriteTo(w)
}

func (r *trackedReadSeeker) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	position, err := r.seeker.Seek(offset, whence)
	if err == nil {
		r.offset = position
	}
	return position, err
}

// ORAS sends each upload attempt from the same offset. Count only progress
// beyond the furthest byte read, even when reads from two attempts overlap.
func (r *trackedReadSeeker) countThrough(end int64) {
	for previous := r.furthest.Load(); end > previous; previous = r.furthest.Load() {
		if r.furthest.CompareAndSwap(previous, end) {
			r.bytesRead.Add(end - previous)
			return
		}
	}
}

type trackedReaderAt struct {
	*trackedReadSeeker
	readerAt io.ReaderAt
}

func (r *trackedReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	n, err := r.readerAt.ReadAt(p, offset)
	if n > 0 {
		r.countThrough(offset + int64(n))
	}
	return n, err
}

// StartReporting reports progress until ctx is canceled or StopReporting is called.
// It does nothing if reporting is already active, the tracker has been stopped,
// or the reporter is nil.
func (tt *Tracker) StartReporting(ctx context.Context) {
	tt.reportMu.Lock()
	defer tt.reportMu.Unlock()
	if tt.reporter == nil || tt.stopReports == nil {
		return
	}
	if tt.reportsDone != nil {
		select {
		case <-tt.reportsDone:
		default:
			return
		}
	}

	stop, done := tt.stopReports, make(chan struct{})
	tt.reportsDone = done
	go func() {
		defer close(done)
		ticker := time.NewTicker(tt.reportInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				tt.reporter(tt.bytesRead.Load(), tt.totalBytes)
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
}

// StopReporting permanently stops reporting and waits for any active callback to finish.
func (tt *Tracker) StopReporting() {
	tt.reportMu.Lock()
	if tt.stopReports != nil {
		close(tt.stopReports)
		tt.stopReports = nil
	}
	done := tt.reportsDone
	tt.reportMu.Unlock()
	if done != nil {
		<-done
	}
}

// Tracker reports progress against totalBytes as bytesRead gets updated
type Tracker struct {
	reporter       Report
	reportInterval time.Duration
	bytesRead      *atomic.Int64
	totalBytes     int64

	reportMu    sync.Mutex
	stopReports chan struct{}
	reportsDone chan struct{}
}

// TrackedTarget wraps an oras.Target to track progress
type TrackedTarget struct {
	oras.Target
	*Tracker
}

// NewTrackedTarget creates a new TrackedTarget. A nil reporter disables reporting.
func NewTrackedTarget(target oras.Target, totalBytes int64, reporter Report) *TrackedTarget {
	tracker := &Tracker{
		reporter:       reporter,
		reportInterval: defaultProgressInterval,
		bytesRead:      &atomic.Int64{},
		totalBytes:     totalBytes,
		stopReports:    make(chan struct{}),
	}
	return &TrackedTarget{
		Target:  target,
		Tracker: tracker,
	}
}

// CopyTarget returns a progress-tracked target for oras.Copy, preserving direct
// reference uploads and blob mounts when the underlying target supports them.
func (tt *TrackedTarget) CopyTarget() oras.Target {
	pusher, canPushReference := tt.Target.(registry.ReferencePusher)
	mounter, canMount := tt.Target.(registry.Mounter)
	if canPushReference {
		target := &trackedReferenceTarget{TrackedTarget: tt, pusher: pusher}
		if canMount {
			return &struct {
				*trackedReferenceTarget
				trackedMounter
			}{target, trackedMounter{tt, mounter}}
		}
		return target
	}
	if canMount {
		return &struct {
			*TrackedTarget
			trackedMounter
		}{tt, trackedMounter{tt, mounter}}
	}
	return tt
}

// Push wraps the target push method with an appropriate tracked reader.
func (tt *TrackedTarget) Push(ctx context.Context, desc ocispec.Descriptor, content io.Reader) error {
	return tt.Target.Push(ctx, desc, tt.trackReader(content, nil))
}

type trackedReferenceTarget struct {
	*TrackedTarget
	pusher registry.ReferencePusher
}

func (tt *trackedReferenceTarget) PushReference(ctx context.Context, desc ocispec.Descriptor, content io.Reader, reference string) error {
	return tt.pusher.PushReference(ctx, desc, tt.trackReader(content, nil), reference)
}

type trackedMounter struct {
	target  *TrackedTarget
	mounter registry.Mounter
}

func (t trackedMounter) Mount(ctx context.Context, desc ocispec.Descriptor, fromRepo string, getContent func() (io.ReadCloser, error)) error {
	if getContent == nil {
		return t.mounter.Mount(ctx, desc, fromRepo, nil)
	}
	return t.mounter.Mount(ctx, desc, fromRepo, func() (io.ReadCloser, error) {
		reader, err := getContent()
		if err != nil {
			return nil, err
		}
		return t.target.trackReader(reader, reader), nil
	})
}

func (tt *TrackedTarget) trackReader(content io.Reader, closer io.Closer) io.ReadCloser {
	reader := &trackedReader{
		reader: content,
		closer: closer,
		count:  func(n int64) { tt.bytesRead.Add(n) },
	}
	seeker, ok := content.(io.Seeker)
	if !ok {
		return reader
	}
	start, err := seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return reader
	}

	// Preserve the interfaces ORAS uses to replay a streamed request body.
	seekable := &trackedReadSeeker{
		trackedReader: reader,
		seeker:        seeker,
		bytesRead:     tt.bytesRead,
		offset:        start,
	}
	seekable.furthest.Store(start)
	reader.count = func(n int64) {
		seekable.offset += n
		seekable.countThrough(seekable.offset)
	}
	if readerAt, ok := content.(io.ReaderAt); ok {
		return &trackedReaderAt{trackedReadSeeker: seekable, readerAt: readerAt}
	}
	return seekable
}
