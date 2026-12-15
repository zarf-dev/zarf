// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestNewRemoteRejectsInvalidReference(t *testing.T) {
	t.Parallel()

	var invalid ref.Reference
	remote, err := NewRemote(t.Context(), invalid, ocispec.Platform{}, RemoteOptions{})
	require.ErrorIs(t, err, errdef.ErrInvalidReference)
	require.Nil(t, remote)
}

func TestNewRemoteTLSVerificationOverride(t *testing.T) {
	t.Parallel()

	const blob = "package layer"
	desc := content.NewDescriptorFromBytes("application/octet-stream", []byte(blob))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := io.WriteString(w, blob)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)
	ref := testutil.OCIReference(t, server.Listener.Addr().String(), "package", "latest", "")

	for _, tt := range []struct {
		name                 string
		override             *bool
		transportSkipsVerify bool
		wantVerificationErr  bool
	}{
		{name: "inherits verification from the transport", wantVerificationErr: true},
		{name: "inherits skipped verification from the transport", transportSkipsVerify: true},
		{name: "overrides the transport to verify", transportSkipsVerify: true, override: new(false), wantVerificationErr: true},
		{name: "overrides the transport to skip verification", override: new(true)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: tt.transportSkipsVerify}}
			remote, err := NewRemote(t.Context(), ref, ocispec.Platform{}, RemoteOptions{
				Transport:             transport,
				InsecureSkipTLSVerify: tt.override,
				CredentialFunc:        credentials.StaticCredentialFunc("", credentials.EmptyCredential),
			})
			require.NoError(t, err)
			got, err := remote.FetchLayer(t.Context(), desc)
			if tt.wantVerificationErr {
				var verificationErr x509.UnknownAuthorityError
				require.ErrorAs(t, err, &verificationErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, []byte(blob), got)
			}
			require.Equal(t, tt.transportSkipsVerify, transport.TLSClientConfig.InsecureSkipVerify)
		})
	}
}
