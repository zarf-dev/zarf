// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package utils provides generic utility functions.
package utils

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/go-containerregistry/pkg/name"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/errdef"
	orasRemote "github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	ociremote "github.com/sigstore/cosign/v3/pkg/oci/remote"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
	"github.com/zarf-dev/zarf/src/types"
)

// GetCosignArtifactsV3 returns signatures and attestations for the given image.
func GetCosignArtifactsV3(ctx context.Context, image string, client *auth.Client, remoteOptions types.RemoteOptions) ([]string, error) {
	if client == nil {
		return nil, fmt.Errorf("auth client is required")
	}
	return getCosignArtifacts(ctx, image, remoteOptions, errdef.ErrNotFound, func(ctx context.Context, reference string, plainHTTP bool) (ocispec.Descriptor, error) {
		ref, err := ociv2.ParseReference(reference)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		repo, err := orasRemote.NewRepository(ref.Registry + "/" + ref.Repository)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		repo.Registry.PlainHTTP = plainHTTP
		repo.Registry.Client = client
		return repo.Resolve(ctx, ref.GetReference())
	})
}

type resolveOCIReference func(context.Context, string, bool) (ocispec.Descriptor, error)

func getCosignArtifacts(ctx context.Context, image string, remoteOptions types.RemoteOptions, notFound error, resolve resolveOCIReference) ([]string, error) {
	l := logger.From(ctx)

	var nameOpts []name.Option
	ref, err := name.ParseReference(image, nameOpts...)
	if err != nil {
		return nil, err
	}

	// This image reference was discovered by scanning a package's resources, not
	// named explicitly on the command line, so remoteOptions.PlainHTTP is not applied
	// to it directly.
	var plainHTTP bool
	if remoteOptions.PlainHTTP {
		plainHTTP, err = ocischeme.From(ctx).UsePlainHTTP(ctx, ref.Context().RegistryStr(), ocischeme.ProbeOptions{InsecureSkipTLSVerify: remoteOptions.InsecureSkipTLSVerify})
		if err != nil {
			// If we can't reach the registry, we can't get the cosign artifacts so log the error and skip it
			l.Debug("could not reach registry for cosign artifact lookup", "image", image, "error", err)
			return nil, nil
		}
	}

	// We get the digest reference for the image specifically so that we can short circuit the
	// `crane` lookup that would otherwise happen in ociremote.SignatureTag and ociremote.AttestationTag
	digestRef, err := imageDigestRef(ctx, image, ref, plainHTTP, resolve)
	if err != nil {
		// If we can't get the digest reference, we can't get the cosign artifacts so log the error and skip it
		l.Debug("could not get digest reference for image", "image", image, "error", err)
		return nil, nil
	}

	sigTag, err := ociremote.SignatureTag(digestRef)
	if err != nil {
		return nil, err
	}
	attTag, err := ociremote.AttestationTag(digestRef)
	if err != nil {
		return nil, err
	}

	var cosignArtifactList = make([]string, 0, 2)

	sigExists, err := existsInRemote(ctx, sigTag.String(), plainHTTP, notFound, resolve)
	if err != nil {
		return nil, err
	}
	if sigExists {
		cosignArtifactList = append(cosignArtifactList, sigTag.String())
	}

	attExists, err := existsInRemote(ctx, attTag.String(), plainHTTP, notFound, resolve)
	if err != nil {
		return nil, err
	}
	if attExists {
		cosignArtifactList = append(cosignArtifactList, attTag.String())
	}

	return cosignArtifactList, nil
}

func imageDigestRef(ctx context.Context, reference string, parsedRef name.Reference, plainHTTP bool, resolve resolveOCIReference) (name.Digest, error) {
	if digestRef, ok := parsedRef.(name.Digest); ok {
		return digestRef, nil
	}

	desc, err := resolve(ctx, reference, plainHTTP)
	if err != nil {
		return name.Digest{}, err
	}
	return name.NewDigest(fmt.Sprintf("%s@%s", parsedRef.Context().Name(), desc.Digest.String()))
}

func existsInRemote(ctx context.Context, reference string, plainHTTP bool, notFound error, resolve resolveOCIReference) (bool, error) {
	if _, err := resolve(ctx, reference, plainHTTP); err != nil {
		if errors.Is(err, notFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
