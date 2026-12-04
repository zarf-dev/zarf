// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"errors"
	"testing"

	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
)

func TestNewOrasRemoteReturnsModifierError(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("registry configuration failed")
	remote, err := ociv2.NewOrasRemote(ociv2.Reference{Registry: "registry.example.com", Repository: "packages/demo"}, ociv2.PlatformForArch("amd64"),
		func(*ociv2.OrasRemote) error { return setupErr })
	require.ErrorIs(t, err, setupErr)
	require.Nil(t, remote)
}

func TestNewOrasRemoteRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	ref := ociv2.Reference{Registry: "registry.example.com", Repository: "packages/demo", Tag: "invalid/tag"}
	remote, err := ociv2.NewOrasRemote(ref, ociv2.PlatformForArch("amd64"))
	require.ErrorIs(t, err, errdef.ErrInvalidReference)
	require.Nil(t, remote)
}
