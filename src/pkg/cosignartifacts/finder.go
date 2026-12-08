// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cosignartifacts discovers Cosign signatures and attestations in OCI registries.
package cosignartifacts

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/go-containerregistry/pkg/name"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	ociremote "github.com/sigstore/cosign/v3/pkg/oci/remote"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/types"
)

// FinderOptions configures registry access for artifact discovery.
type FinderOptions struct {
	types.RemoteOptions
	// PreAuthHosts optionally primes Docker credentials for these registry hosts
	// before the first lookup. Registry ping failures are ignored.
	PreAuthHosts map[string]struct{}
}

// Finder looks up image signatures and attestations, reusing registry
// authentication across lookups.
type Finder struct {
	client        *auth.Client
	remoteOptions types.RemoteOptions
}

// NewFinder creates a finder that uses Docker credentials.
func NewFinder(ctx context.Context, opts FinderOptions) (*Finder, error) {
	client, err := ociv2.NewAuthClientFromDocker(ctx, opts.InsecureSkipTLSVerify, 0, opts.PreAuthHosts)
	if err != nil {
		return nil, err
	}
	return &Finder{client: client, remoteOptions: opts.RemoteOptions}, nil
}

// Lookup returns the signature and attestation references found for image.
func (f *Finder) Lookup(ctx context.Context, image string) ([]string, error) {
	l := logger.From(ctx)
	ref, err := name.ParseReference(image)
	if err != nil {
		return nil, err
	}

	// Discovered registries negotiate their transport even when plain HTTP is allowed.
	var plainHTTP bool
	if f.remoteOptions.PlainHTTP {
		plainHTTP, err = ocischeme.From(ctx).UsePlainHTTP(ctx, ref.Context().RegistryStr(), ocischeme.ProbeOptions{InsecureSkipTLSVerify: f.remoteOptions.InsecureSkipTLSVerify})
		if err != nil {
			l.Debug("could not reach registry for cosign artifact lookup", "image", image, "error", err)
			return nil, nil
		}
	}

	// Passing the digest to Cosign lets it derive both tags locally.
	digestRef, err := f.imageDigestRef(ctx, image, ref, plainHTTP)
	if err != nil {
		l.Debug("could not get digest reference for image", "image", image, "error", err)
		return nil, nil
	}

	signature, err := ociremote.SignatureTag(digestRef)
	if err != nil {
		return nil, err
	}
	attestation, err := ociremote.AttestationTag(digestRef)
	if err != nil {
		return nil, err
	}

	artifacts := make([]string, 0, 2)
	for _, tag := range []name.Tag{signature, attestation} {
		reference := tag.String()
		if _, err := f.resolve(ctx, reference, plainHTTP); err != nil {
			if errors.Is(err, errdef.ErrNotFound) {
				continue
			}
			return nil, err
		}
		artifacts = append(artifacts, reference)
	}
	return artifacts, nil
}

func (f *Finder) imageDigestRef(ctx context.Context, reference string, parsedRef name.Reference, plainHTTP bool) (name.Digest, error) {
	if digestRef, ok := parsedRef.(name.Digest); ok {
		return digestRef, nil
	}
	desc, err := f.resolve(ctx, reference, plainHTTP)
	if err != nil {
		return name.Digest{}, err
	}
	return name.NewDigest(fmt.Sprintf("%s@%s", parsedRef.Context().Name(), desc.Digest.String()))
}

func (f *Finder) resolve(ctx context.Context, reference string, plainHTTP bool) (ocispec.Descriptor, error) {
	ref, err := ociref.Parse(reference)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	repo, err := remote.NewRepository(ref.Registry + "/" + ref.Repository)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	repo.Registry.PlainHTTP = plainHTTP
	repo.Registry.Client = f.client
	return repo.Resolve(ctx, ref.GetReference())
}
