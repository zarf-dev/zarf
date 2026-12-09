// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cache creates cache-backed ORAS read targets.
package cache

import (
	"context"
	"errors"
	"io"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content"
	orascache "github.com/oras-project/oras-go/v3/content/cache"
	"github.com/oras-project/oras-go/v3/errdef"
)

// New wraps source with ORAS's cache backed by storage. Reads can finish even
// when another writer populates the cache with the same blob.
func New(source oras.ReadOnlyTarget, storage content.Storage) oras.ReadOnlyTarget {
	return orascache.CacheReadOnlyTarget(source, sharedStorage{Storage: storage})
}

type sharedStorage struct {
	content.Storage
}

func (s sharedStorage) Push(ctx context.Context, desc ocispec.Descriptor, reader io.Reader) error {
	err := s.Storage.Push(ctx, desc, reader)
	if errors.Is(err, errdef.ErrAlreadyExists) {
		// Another pull populated the cache. Drain any remaining bytes so the
		// read can finish even if the storage returned before consuming them.
		_, err = io.Copy(io.Discard, reader)
	}
	return err
}
