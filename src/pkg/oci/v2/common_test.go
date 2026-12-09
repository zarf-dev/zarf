// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"
	"errors"
	"testing"

	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/stretchr/testify/require"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
)

func TestNewOrasRemoteReturnsModifierError(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("registry configuration failed")
	remote, err := NewOrasRemote(t.Context(), ociref.Reference{Registry: "registry.example.com", Repository: "packages/demo"}, PlatformForArch("amd64"),
		func(context.Context, *OrasRemote) error { return setupErr })
	require.ErrorIs(t, err, setupErr)
	require.Nil(t, remote)
}

func TestNewOrasRemoteRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	ref := ociref.Reference{Registry: "registry.example.com", Repository: "packages/demo", Tag: "invalid/tag"}
	remote, err := NewOrasRemote(t.Context(), ref, PlatformForArch("amd64"))
	require.ErrorIs(t, err, errdef.ErrInvalidReference)
	require.Nil(t, remote)
}
