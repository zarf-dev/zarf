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

func TestRemoveDuplicateDescriptorsUsesCompleteDigests(t *testing.T) {
	t.Parallel()

	first := ocispec.Descriptor{Digest: godigest.FromString("resource"), Size: 1}
	otherAlgorithm := ocispec.Descriptor{Digest: godigest.Digest("other:" + first.Digest.Encoded()), Size: 1}
	malformed := ocispec.Descriptor{Digest: "malformed", Size: 1}

	result := spec.RemoveDuplicateDescriptors([]ocispec.Descriptor{{}, first, otherAlgorithm, first, malformed})
	require.Equal(t, []ocispec.Descriptor{first, otherAlgorithm, malformed}, result)
}
