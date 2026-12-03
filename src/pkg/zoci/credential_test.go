// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"oras.land/oras-go/v2/registry/remote/auth"
)

func TestRemoteCredentialProviders(t *testing.T) {
	t.Parallel()

	credential := credentials.Credential{Username: "registry-user", Password: "registry-password"}
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[]}`)
	manifestDigest := digest.FromBytes(manifest)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/test/manifests/latest" {
			http.NotFound(w, r)
			return
		}
		username, password, ok := r.BasicAuth()
		if !ok || username != credential.Username || password != credential.Password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test-registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
		w.Header().Set("Content-Length", strconv.Itoa(len(manifest)))
		w.Header().Set("Docker-Content-Digest", manifestDigest.String())
		if r.Method == http.MethodGet {
			if _, err := w.Write(manifest); err != nil {
				t.Error(err)
			}
		}
	}))
	t.Cleanup(server.Close)
	host := strings.TrimPrefix(server.URL, "https://")
	registryTLS := &pki.GeneratedPKI{CA: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})}
	ref := oci.Reference{Registry: host, Repository: "test", Tag: "latest"}
	platform := ocipackage.PlatformForArch("amd64")
	provider := func(_ context.Context, registry string) (credentials.Credential, error) {
		if registry != host {
			return credentials.Credential{}, fmt.Errorf("unexpected registry %q", registry)
		}
		return credential, nil
	}

	t.Run("legacy ORAS callback", func(t *testing.T) {
		remote, err := NewRemote(t.Context(), ref.String(), platform, RemoteClientOptions{
			CredentialFunc: auth.StaticCredential(host, auth.Credential{
				Username: credential.Username,
				Password: credential.Password,
			}),
			RegistryTLS: registryTLS,
		})
		require.NoError(t, err)
		desc, err := remote.ResolveRoot(t.Context())
		require.NoError(t, err)
		require.Equal(t, manifestDigest, desc.Digest)
	})

	t.Run("Zarf provider takes precedence on the existing remote", func(t *testing.T) {
		remote, err := NewRemote(t.Context(), ref.String(), platform, RemoteClientOptions{
			CredentialProvider: provider,
			CredentialFunc:     auth.StaticCredential(host, auth.EmptyCredential),
			RegistryTLS:        registryTLS,
		})
		require.NoError(t, err)
		desc, err := remote.ResolveRoot(t.Context())
		require.NoError(t, err)
		require.Equal(t, manifestDigest, desc.Digest)
	})

	t.Run("Zarf provider on the package remote", func(t *testing.T) {
		remote, err := NewPackageRemote(t.Context(), ref, platform, PackageRemoteOptions{
			CredentialProvider: provider,
			RegistryTLS:        registryTLS,
		})
		require.NoError(t, err)
		desc, err := remote.ResolveRoot(t.Context())
		require.NoError(t, err)
		require.Equal(t, manifestDigest, desc.Digest)
	})
}
