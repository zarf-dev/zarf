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
	"github.com/oras-project/oras-go/v3/registry"
)

// New wraps source with a caching layer backed by storage.
// The returned target preserves registry.ReferenceFetcher, registry.ReferenceParser,
// and registry.ReferrerLister when the source implements them. Reference parsing
// and referrer listing always go to the source.
//
// Descriptor fetches check the cache before contacting the source. A reference
// fetch calls the source's FetchReference to get the current descriptor, even
// on a cache hit. A hit serves the cached body and closes the source body.
func New(source oras.ReadOnlyTarget, storage content.Storage) oras.ReadOnlyTarget {
	storage = sharedStorage{Storage: storage}
	cached := orascache.CacheReadOnlyTarget(source, storage)
	fetcher, ok := source.(registry.ReferenceFetcher)
	if !ok {
		return cached
	}

	target := &referenceTarget{ReadOnlyTarget: cached, fetcher: fetcher, storage: storage}
	parser, canParse := cached.(registry.ReferenceParser)
	lister, canList := cached.(registry.ReferrerLister)
	switch {
	case canParse && canList:
		return &struct {
			*referenceTarget
			registry.ReferenceParser
			registry.ReferrerLister
		}{target, parser, lister}
	case canParse:
		return &struct {
			*referenceTarget
			registry.ReferenceParser
		}{target, parser}
	case canList:
		return &struct {
			*referenceTarget
			registry.ReferrerLister
		}{target, lister}
	default:
		return target
	}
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

type referenceTarget struct {
	oras.ReadOnlyTarget
	fetcher registry.ReferenceFetcher
	storage content.Storage
}

// FetchReference opens the reference directly so registries that only support
// GET can still serve it. ORAS handles caching the returned body.
func (t *referenceTarget) FetchReference(ctx context.Context, reference string) (ocispec.Descriptor, io.ReadCloser, error) {
	desc, body, err := t.fetcher.FetchReference(ctx, reference)
	if err != nil {
		return ocispec.Descriptor{}, nil, err
	}
	source := &prefetchedTarget{ReadOnlyTarget: t.ReadOnlyTarget, body: body}
	reader, err := orascache.CacheReadOnlyTarget(source, t.storage).Fetch(ctx, desc)
	if source.body != nil {
		// On a cache hit, ORAS returns a cached reader and leaves the original
		// response with us.
		err = errors.Join(err, source.body.Close())
	}
	if err != nil {
		if reader != nil {
			err = errors.Join(err, reader.Close())
		}
		return ocispec.Descriptor{}, nil, err
	}
	return desc, reader, nil
}

// prefetchedTarget transfers ownership of the open response when ORAS calls Fetch.
type prefetchedTarget struct {
	oras.ReadOnlyTarget
	body io.ReadCloser
}

func (t *prefetchedTarget) Fetch(context.Context, ocispec.Descriptor) (io.ReadCloser, error) {
	body := t.body
	t.body = nil
	return body, nil
}
