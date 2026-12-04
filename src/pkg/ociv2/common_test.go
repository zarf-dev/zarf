// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/ociv2"
)

func TestNewOrasRemoteReturnsModifierError(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("registry configuration failed")
	remote, err := ociv2.NewOrasRemote("registry.example.com/packages/demo", ociv2.PlatformForArch("amd64"),
		func(*ociv2.OrasRemote) error { return setupErr })
	require.ErrorIs(t, err, setupErr)
	require.Nil(t, remote)
}
