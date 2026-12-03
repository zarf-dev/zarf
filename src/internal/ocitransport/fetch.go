// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocitransport

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
)

// FetchVerified opens a stream that verifies the descriptor at EOF.
func (r *Repository) FetchVerified(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	if desc.Size < 0 {
		return nil, content.ErrInvalidDescriptorSize
	}
	body, err := r.Fetch(ctx, desc)
	if err != nil {
		return nil, err
	}
	return &verifiedReader{VerifyReader: content.NewVerifyReader(body, desc), closer: body}, nil
}

type verifiedReader struct {
	*content.VerifyReader
	closer io.Closer
}

func (r *verifiedReader) Read(p []byte) (int, error) {
	n, err := r.VerifyReader.Read(p)
	if errors.Is(err, io.EOF) {
		if err := r.Verify(); err != nil {
			return n, err
		}
	}
	return n, err
}

func (r *verifiedReader) Close() error { return r.closer.Close() }

// ReadContent reads and verifies a descriptor, and surfaces errors closing its stream.
func ReadContent(ctx context.Context, source content.Fetcher, desc ocispec.Descriptor) (_ []byte, err error) {
	reader, err := source.Fetch(ctx, desc)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, reader.Close()) }()
	return content.ReadAll(reader, desc)
}

// FetchJSON reads a verified descriptor and decodes it as JSON.
func FetchJSON[T any](ctx context.Context, source content.Fetcher, desc ocispec.Descriptor) (result T, err error) {
	body, err := ReadContent(ctx, source, desc)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(body, &result)
	return result, err
}
