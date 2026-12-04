// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/ociref"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
)

func TestNewOrasRemoteReturnsModifierError(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("registry configuration failed")
	remote, err := ociv2.NewOrasRemote(t.Context(), ociref.Reference{Registry: "registry.example.com", Repository: "packages/demo"}, ociv2.PlatformForArch("amd64"),
		func(context.Context, *ociv2.OrasRemote) error { return setupErr })
	require.ErrorIs(t, err, setupErr)
	require.Nil(t, remote)
}

func TestNewOrasRemoteRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	ref := ociref.Reference{Registry: "registry.example.com", Repository: "packages/demo", Tag: "invalid/tag"}
	remote, err := ociv2.NewOrasRemote(t.Context(), ref, ociv2.PlatformForArch("amd64"))
	require.ErrorIs(t, err, ociref.ErrInvalidReference)
	require.Nil(t, remote)
}
