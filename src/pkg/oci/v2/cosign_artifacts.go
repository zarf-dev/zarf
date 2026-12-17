// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"errors"
	"fmt"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
)

// CosignArtifactKind selects a legacy Cosign tag suffix.
type CosignArtifactKind string

const (
	// CosignSignature selects the .sig tag.
	CosignSignature CosignArtifactKind = "sig"
	// CosignAttestation selects the .att tag.
	CosignAttestation CosignArtifactKind = "att"
	// CosignSBOM selects the standalone .sbom tag.
	CosignSBOM CosignArtifactKind = "sbom"
)

// TaggedArtifact identifies a tag and the descriptor it resolved to. The tag
// alone provides no evidence that the artifact refers to the subject.
type TaggedArtifact struct {
	Reference  ref.Reference
	Descriptor ocispec.Descriptor
}

// FindCosignArtifacts resolves legacy digest-derived Cosign tags in the remote's
// repository. Results follow the requested kind order, with missing tags skipped.
// An empty list of kinds selects no tags.
func (o *Remote) FindCosignArtifacts(ctx context.Context, subject digest.Digest, kinds ...CosignArtifactKind) ([]TaggedArtifact, error) {
	if err := subject.Validate(); err != nil {
		return nil, fmt.Errorf("invalid subject digest %q: %w", subject, err)
	}
	if len(kinds) == 0 {
		return nil, nil
	}

	prefix := subject.Algorithm().String() + "-" + subject.Encoded() + "."
	references := make([]ref.Reference, 0, len(kinds))
	for _, kind := range kinds {
		switch kind {
		case CosignSignature, CosignAttestation, CosignSBOM:
		default:
			return nil, fmt.Errorf("unknown Cosign artifact kind %q", kind)
		}
		tag := prefix + string(kind)
		reference, err := ref.NewReference(o.ref.Registry(), o.ref.Repository(), tag, "")
		if err != nil {
			return nil, fmt.Errorf("invalid artifact tag %q: %w", tag, err)
		}
		references = append(references, reference)
	}

	var artifacts []TaggedArtifact
	for _, reference := range references {
		desc, err := o.repo.Resolve(ctx, reference.Tag())
		if errors.Is(err, errdef.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolving artifact tag %s: %w", reference, err)
		}
		artifacts = append(artifacts, TaggedArtifact{Reference: reference, Descriptor: desc})
	}
	return artifacts, nil
}
