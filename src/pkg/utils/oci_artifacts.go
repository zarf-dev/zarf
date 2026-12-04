// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package utils provides generic utility functions.
package utils

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/errdef"
	orasRemote "github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
	ociremote "github.com/sigstore/cosign/v3/pkg/oci/remote"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/types"
)

// GetCosignArtifacts returns signatures and attestations for the given image.
func GetCosignArtifacts(ctx context.Context, image string, client *auth.Client, remoteOptions types.RemoteOptions) ([]string, error) {
	l := logger.From(ctx)

	var nameOpts []name.Option
	if client == nil {
		return nil, fmt.Errorf("auth client is required")
	}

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
	digestRef, err := imageDigestRef(ctx, image, ref, client, plainHTTP)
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

	sigExists, err := existsInRemote(ctx, sigTag.String(), client, plainHTTP)
	if err != nil {
		return nil, err
	}
	if sigExists {
		cosignArtifactList = append(cosignArtifactList, sigTag.String())
	}

	attExists, err := existsInRemote(ctx, attTag.String(), client, plainHTTP)
	if err != nil {
		return nil, err
	}
	if attExists {
		cosignArtifactList = append(cosignArtifactList, attTag.String())
	}

	return cosignArtifactList, nil
}

func imageDigestRef(ctx context.Context, reference string, parsedRef name.Reference, client *auth.Client, plainHTTP bool) (name.Digest, error) {
	if digestRef, ok := parsedRef.(name.Digest); ok {
		return digestRef, nil
	}

	ref, err := properties.NewReference(reference)
	if err != nil {
		return name.Digest{}, err
	}
	repo, err := orasRemote.NewRepository(ref.Registry + "/" + ref.Repository)
	if err != nil {
		return name.Digest{}, err
	}
	repo.Registry.PlainHTTP = plainHTTP
	repo.Registry.Client = client

	desc, err := oras.Resolve(ctx, repo, ref.GetReference(), oras.DefaultResolveOptions)
	if err != nil {
		return name.Digest{}, err
	}

	digestRef, err := name.NewDigest(fmt.Sprintf("%s@%s", parsedRef.Context().Name(), desc.Digest.String()))
	if err != nil {
		return name.Digest{}, err
	}

	return digestRef, nil
}

func existsInRemote(ctx context.Context, reference string, client *auth.Client, plainHTTP bool) (bool, error) {
	ref, err := properties.NewReference(reference)
	if err != nil {
		return false, err
	}
	repo, err := orasRemote.NewRepository(ref.Registry + "/" + ref.Repository)
	if err != nil {
		return false, err
	}
	repo.Registry.PlainHTTP = plainHTTP
	repo.Registry.Client = client

	_, err = oras.Resolve(ctx, repo, ref.GetReference(), oras.DefaultResolveOptions)
	if err != nil {
		if errors.Is(err, errdef.ErrNotFound) {
			return false, nil
		}

		return false, err
	}

	return true, nil
}
