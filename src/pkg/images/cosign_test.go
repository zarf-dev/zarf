// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package images_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
	"github.com/zarf-dev/zarf/src/types"
)

func TestGetCosignArtifacts(t *testing.T) {
	const username, password = "registry-user", "registry-password"
	signedDigest := digest.FromString("signed manifest")
	attestedDigest := digest.FromString("attested manifest")
	signedTag := strings.Replace(signedDigest.String(), ":", "-", 1)
	attestedTag := strings.Replace(attestedDigest.String(), ":", "-", 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != username || pass != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}

		var manifestDigest digest.Digest
		switch r.URL.Path {
		case "/v2/signed/manifests/latest", "/v2/signed/manifests/" + signedTag + ".sig", "/v2/signed/manifests/" + signedTag + ".att":
			manifestDigest = signedDigest
		case "/v2/attested/manifests/" + attestedTag + ".att":
			manifestDigest = attestedDigest
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
		w.Header().Set("Content-Length", "100")
		w.Header().Set("Docker-Content-Digest", manifestDigest.String())
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	host := strings.TrimPrefix(server.URL, "https://")
	refs := []string{host + "/attested@" + attestedDigest.String(), host + "/missing:latest", host + "/signed:latest"}
	want := []string{host + "/attested:" + attestedTag + ".att", host + "/signed:" + signedTag + ".sig", host + "/signed:" + signedTag + ".att"}
	remoteOptions := types.RemoteOptions{InsecureSkipTLSVerify: true}

	t.Run("Docker credentials", func(t *testing.T) {
		configDir := t.TempDir()
		t.Setenv("DOCKER_CONFIG", configDir)
		encoded := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		config := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, host, encoded)
		require.NoError(t, os.WriteFile(filepath.Join(configDir, "config.json"), []byte(config), 0o600))

		artifacts, err := images.GetCosignArtifacts(t.Context(), refs, images.CosignLookupOptions{RemoteOptions: remoteOptions})
		require.NoError(t, err)
		require.Equal(t, want, artifacts)
	})

	t.Run("caller credentials", func(t *testing.T) {
		configDir := t.TempDir()
		t.Setenv("DOCKER_CONFIG", configDir)
		require.NoError(t, os.WriteFile(filepath.Join(configDir, "config.json"), []byte("invalid Docker config"), 0o600))
		provider := func(_ context.Context, registry string) (credentials.Credential, error) {
			if registry != host {
				return credentials.Credential{}, fmt.Errorf("unexpected registry %q", registry)
			}
			return credentials.Credential{Username: username, Password: password}, nil
		}

		artifacts, err := images.GetCosignArtifacts(t.Context(), refs, images.CosignLookupOptions{
			RemoteOptions:      remoteOptions,
			CredentialProvider: provider,
		})
		require.NoError(t, err)
		require.Equal(t, want, artifacts)
	})
}
