// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2

import (
	"context"
	"errors"
	"net/http"
	"testing"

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
	require.ErrorIs(t, err, ociref.ErrInvalidReference)
	require.Nil(t, remote)
}

func TestNewOrasRemoteRejectsUnsupportedTransportForTLSVerification(t *testing.T) {
	t.Parallel()

	ref := ociref.Reference{Registry: "registry.example.com", Repository: "packages/demo"}
	remote, err := NewOrasRemote(t.Context(), ref, PlatformForArch("amd64"),
		func(_ context.Context, o *OrasRemote) error {
			o.progTransport.Base = http.NewFileTransport(http.Dir(t.TempDir()))
			return nil
		},
		WithInsecureSkipVerify(false),
	)
	require.ErrorContains(t, err, "TLS verification setting requires a non-nil *http.Transport")
	require.Nil(t, remote)
}
