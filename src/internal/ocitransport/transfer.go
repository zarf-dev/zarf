// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/errdef"
)

// Push uploads content by digest.
func (r *Repository) Push(ctx context.Context, desc ocispec.Descriptor, body io.Reader) error {
	return ClassifyError(r.repo.Push(ctx, desc, body))
}

// PushManifestByDigest uploads manifest or index bytes without applying a tag.
func (r *Repository) PushManifestByDigest(ctx context.Context, mediaType string, data []byte) (ocispec.Descriptor, error) {
	desc := content.NewDescriptorFromBytes(mediaType, data)
	if err := r.Push(ctx, desc, bytes.NewReader(data)); err != nil {
		return ocispec.Descriptor{}, err
	}
	return desc, nil
}

// CopyBlob streams a blob into a content store that verifies the descriptor.
func CopyBlob(ctx context.Context, source content.Fetcher, target content.Pusher, desc ocispec.Descriptor) (err error) {
	reader, err := source.Fetch(ctx, desc)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, reader.Close())
	}()
	err = target.Push(ctx, desc, reader)
	if errors.Is(err, errdef.ErrAlreadyExists) {
		return nil
	}
	return err
}

// PushGraph uploads the manifest and its dependencies without applying a tag.
func (r *Repository) PushGraph(ctx context.Context, source content.ReadOnlyStorage, root ocispec.Descriptor, concurrency int, log *slog.Logger, totalSize int64, report func(int64, int64)) error {
	return PushGraph(ctx, source, r.repo, root, concurrency, log, totalSize, report)
}

// PushGraph uploads the manifest and its dependencies with optional progress reporting.
func PushGraph(ctx context.Context, source content.ReadOnlyStorage, target oras.Target, root ocispec.Descriptor, concurrency int, log *slog.Logger, totalSize int64, report func(int64, int64)) error {
	if report != nil {
		tracked := NewTrackedTarget(target, totalSize, report)
		tracked.StartReporting(ctx)
		defer tracked.StopReporting()
		target = tracked
	}

	opts := DefaultCopyOptions(log)
	opts.Concurrency = concurrency
	return ClassifyError(oras.CopyGraph(ctx, source, target, root, opts.CopyGraphOptions))
}

// CopyByDigest transfers a resolved manifest and its dependencies to the destination.
func (r *Repository) CopyByDigest(ctx context.Context, source *Repository, root digest.Digest, concurrency int, log *slog.Logger) (ocispec.Descriptor, error) {
	opts := DefaultCopyOptions(log)
	opts.Concurrency = concurrency
	desc, err := oras.Copy(ctx, source.repo, root.String(), r.repo, "", opts)
	return desc, ClassifyError(err)
}

// DefaultCopyOptions configures per-descriptor logging for transfers.
func DefaultCopyOptions(log *slog.Logger) oras.CopyOptions {
	opts := oras.DefaultCopyOptions
	opts.OnCopySkipped = func(_ context.Context, desc ocispec.Descriptor) error {
		logLayer(log, desc, "skipped")
		return nil
	}
	opts.PostCopy = func(_ context.Context, desc ocispec.Descriptor) error {
		logLayer(log, desc, "copied")
		return nil
	}
	return opts
}

func logLayer(log *slog.Logger, desc ocispec.Descriptor, operation string) {
	title := desc.Annotations[ocispec.AnnotationTitle]
	if title == "" {
		title = fmt.Sprintf("[%s]", desc.MediaType)
	}
	digest := desc.Digest.Encoded()
	if len(digest) > 12 {
		digest = digest[:12]
	}
	log.Debug("operation successful", "layer", fmt.Sprintf("%s %s", digest, title), "operation", operation)
}

// PackManifest encodes an OCI 1.1 manifest for a config and layers.
func PackManifest(ctx context.Context, configMediaType string, config []byte, layers []ocispec.Descriptor, annotations map[string]string) (ocispec.Descriptor, ocispec.Descriptor, []byte, error) {
	store := memory.New()
	configDesc := content.NewDescriptorFromBytes(configMediaType, config)
	root, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, "", oras.PackManifestOptions{
		Layers:              layers,
		ConfigDescriptor:    &configDesc,
		ManifestAnnotations: annotations,
	})
	if err != nil {
		return ocispec.Descriptor{}, ocispec.Descriptor{}, nil, fmt.Errorf("unable to pack manifest: %w", ClassifyError(err))
	}
	reader, err := store.Fetch(ctx, root)
	if err != nil {
		return ocispec.Descriptor{}, ocispec.Descriptor{}, nil, fmt.Errorf("fetching packed manifest: %w", ClassifyError(err))
	}
	manifest, readErr := io.ReadAll(reader)
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return ocispec.Descriptor{}, ocispec.Descriptor{}, nil, fmt.Errorf("reading packed manifest: %w", err)
	}
	return root, configDesc, manifest, nil
}
