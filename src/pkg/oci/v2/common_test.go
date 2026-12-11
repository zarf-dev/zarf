// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"context"
	"errors"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestNewOrasRemoteReturnsModifierError(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("registry configuration failed")
	remote, err := NewRemote(t.Context(), testutil.OCIReference(t, "registry.example.com", "packages/demo", "", ""), ocispec.Platform{},
		func(context.Context, *Remote) error { return setupErr })
	require.ErrorIs(t, err, setupErr)
	require.Nil(t, remote)
}

func TestNewOrasRemoteRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	var invalid ref.Reference
	remote, err := NewRemote(t.Context(), invalid, ocispec.Platform{})
	require.ErrorIs(t, err, errdef.ErrInvalidReference)
	require.Nil(t, remote)
}

func TestWithMaxChunkSize(t *testing.T) {
	t.Parallel()

	reference := testutil.OCIReference(t, "registry.example.com", "packages/demo", "", "")
	for _, tc := range []struct {
		name    string
		size    int64
		wantErr string
	}{
		{name: "zero keeps monolithic uploads", size: 0},
		{name: "positive sets chunk size", size: 5 * 1024 * 1024},
		{name: "negative is rejected", size: -1, wantErr: "max chunk size cannot be negative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			remote, err := NewRemote(t.Context(), reference, ocispec.Platform{}, WithMaxChunkSize(tc.size))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.size, remote.Repo().MaxChunkSize)
		})
	}
}
