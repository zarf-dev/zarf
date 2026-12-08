// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cosignartifacts

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/stretchr/testify/require"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

func TestFinderAuthenticates(t *testing.T) {
	ctx := t.Context()
	const username, password = "registry-user", "registry-password"
	address := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
	dockerConfig := t.TempDir()
	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	config := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, address, auth)
	require.NoError(t, os.WriteFile(filepath.Join(dockerConfig, "config.json"), []byte(config), 0o600))
	t.Setenv("DOCKER_CONFIG", dockerConfig)

	repository := address + "/example"
	repo, err := remote.NewRepository(repository)
	require.NoError(t, err)
	repo.Registry.Client, err = ociv2.NewAuthClientFromDocker(ctx, true, 0, nil)
	require.NoError(t, err)
	manifest := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	require.NoError(t, repo.Tag(ctx, manifest, "v1"))
	signatureTag := manifest.Digest.Algorithm().String() + "-" + manifest.Digest.Encoded() + ".sig"
	require.NoError(t, repo.Tag(ctx, manifest, signatureTag))

	for _, tt := range []struct {
		name         string
		preAuthHosts map[string]struct{}
	}{
		{name: "on demand"},
		{name: "pre-authenticated", preAuthHosts: map[string]struct{}{address: {}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			finder, err := NewFinder(t.Context(), FinderOptions{
				RemoteOptions: types.RemoteOptions{InsecureSkipTLSVerify: true},
				PreAuthHosts:  tt.preAuthHosts,
			})
			require.NoError(t, err)
			artifacts, err := finder.Lookup(t.Context(), repository+":v1")
			require.NoError(t, err)
			require.Equal(t, []string{repository + ":" + signatureTag}, artifacts)
		})
	}
}
