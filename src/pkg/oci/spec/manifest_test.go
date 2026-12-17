// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package spec_test

import (
	"testing"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
)

func TestLocateLayer(t *testing.T) {
	t.Parallel()

	descriptor := ocispec.Descriptor{
		Digest:      godigest.FromString("resource"),
		Size:        1,
		Annotations: map[string]string{ocispec.AnnotationTitle: "sboms/images/resource.json"},
	}
	digestMatch := ocispec.Descriptor{
		Digest:      godigest.SHA512.FromString("digest-match"),
		Size:        2,
		Annotations: map[string]string{ocispec.AnnotationTitle: "sboms/images/digest-match.json"},
	}
	titleBeforeDigest := ocispec.Descriptor{
		Digest:      godigest.FromString("title-before-digest"),
		Size:        3,
		Annotations: map[string]string{ocispec.AnnotationTitle: digestMatch.Digest.Encoded()},
	}
	malformed := ocispec.Descriptor{Digest: "malformed", Size: 1}
	manifest := &ocispec.Manifest{Layers: []ocispec.Descriptor{malformed, descriptor, titleBeforeDigest, digestMatch}}

	require.Equal(t, descriptor, spec.LocateLayer(manifest, "sboms/images/resource.json"))
	require.Equal(t, digestMatch, spec.LocateLayer(manifest, digestMatch.Digest.String()))
	require.Equal(t, digestMatch, spec.LocateLayer(manifest, digestMatch.Digest.Encoded()))
	require.Equal(t, ocispec.Descriptor{}, spec.LocateLayer(manifest, "missing"))
	require.Equal(t, ocispec.Descriptor{}, spec.LocateLayer(nil, "missing"))
}
