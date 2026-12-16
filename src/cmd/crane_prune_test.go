// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestRegistryPruneTagListErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		code    string
		wantErr bool
	}{
		{name: "skips repository on NAME_UNKNOWN", status: http.StatusNotFound, code: "NAME_UNKNOWN"},
		{name: "aborts on DENIED", status: http.StatusForbidden, code: "DENIED", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			// Emulate Distribution, which fails tag listing for digest-only repositories.
			reg := registry.New()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/library/digest-only/tags/list" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tt.status)
					if _, err := fmt.Fprintf(w, `{"errors":[{"code":%q}]}`, tt.code); err != nil {
						t.Error(err)
					}
					return
				}
				reg.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			address := strings.TrimPrefix(srv.URL, "http://")
			options := []crane.Option{crane.Insecure}

			push := func(ref string) string {
				img, err := random.Image(256, 1)
				require.NoError(t, err)
				require.NoError(t, crane.Push(img, ref, options...))
				d, err := img.Digest()
				require.NoError(t, err)
				return d.String()
			}
			keptDigest := push(address + "/library/kept:latest")
			unusedDigest := push(address + "/library/unused:latest")

			img, err := random.Image(256, 1)
			require.NoError(t, err)
			d, err := img.Digest()
			require.NoError(t, err)
			digestOnlyRef := address + "/library/digest-only@" + d.String()
			require.NoError(t, crane.Push(img, digestOnlyRef, options...))

			packages := []state.DeployedPackage{{
				Data: v1alpha1.ZarfPackage{Components: []v1alpha1.ZarfComponent{
					{Name: "airgap", Images: []string{"docker.io/library/kept:latest"}},
				}},
				DeployedComponents: []state.DeployedComponent{{Name: "airgap"}},
			}}

			err = doPruneImagesForPackages(ctx, options, &state.State{}, packages, address, true, false)
			unusedRef := address + "/library/unused@" + unusedDigest
			if tt.wantErr {
				require.ErrorContains(t, err, tt.code)
				_, err = crane.Manifest(unusedRef, options...)
				require.NoError(t, err)
			} else {
				require.NoError(t, err)
				_, err = crane.Manifest(unusedRef, options...)
				require.Error(t, err)
			}
			_, err = crane.Manifest(address+"/library/kept@"+keptDigest, options...)
			require.NoError(t, err)
			_, err = crane.Manifest(digestOnlyRef, options...)
			require.NoError(t, err)
		})
	}
}
