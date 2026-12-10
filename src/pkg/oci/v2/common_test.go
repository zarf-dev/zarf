// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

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
	remote, err := NewOrasRemote(t.Context(), testutil.OCIReference(t, "registry.example.com", "packages/demo", "", ""), ocispec.Platform{},
		func(context.Context, *Remote) error { return setupErr })
	require.ErrorIs(t, err, setupErr)
	require.Nil(t, remote)
}

func TestNewOrasRemoteRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	var invalid ref.Reference
	remote, err := NewOrasRemote(t.Context(), invalid, ocispec.Platform{})
	require.ErrorIs(t, err, errdef.ErrInvalidReference)
	require.Nil(t, remote)
}
