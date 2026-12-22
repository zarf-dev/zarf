// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
)

func TestDeployedPackageDigestJSON(t *testing.T) {
	t.Parallel()
	for _, value := range []digest.Digest{"", digest.FromString("manifest"), digest.SHA512.FromString("manifest")} {
		t.Run(value.String(), func(t *testing.T) {
			// The pre-existing wire representation uses strings for all digest fields.
			data := fmt.Appendf(nil, `{"name":"test","digest":%q,"events":[{"digest":%q,"configDigest":%q}]}`, value, value, value)
			var deployed DeployedPackage
			require.NoError(t, json.Unmarshal(data, &deployed))
			require.Equal(t, value, deployed.Digest)
			require.Equal(t, value, deployed.Events[0].Digest)
			require.Equal(t, value, deployed.Events[0].ConfigDigest)
			encoded, err := json.Marshal(deployed)
			require.NoError(t, err)
			var legacy struct {
				Digest string `json:"digest"`
				Events []struct {
					Digest       string `json:"digest"`
					ConfigDigest string `json:"configDigest"`
				} `json:"events"`
			}
			require.NoError(t, json.Unmarshal(encoded, &legacy))
			require.Equal(t, value.String(), legacy.Digest)
			require.Equal(t, value.String(), legacy.Events[0].Digest)
			require.Equal(t, value.String(), legacy.Events[0].ConfigDigest)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(encoded, &fields))
			require.Contains(t, fields, "digest", "the top-level digest must not be omitted")
			var events []map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(fields["events"], &events))
			if value == "" {
				require.NotContains(t, events[0], "digest")
				require.NotContains(t, events[0], "configDigest")
			}
		})
	}

	var legacy DeployedPackage
	require.NoError(t, json.Unmarshal([]byte(`{"name":"legacy"}`), &legacy))
	require.Empty(t, legacy.Digest)
	require.Empty(t, legacy.Events)
}

func TestDeployedPackageInvalidDigests(t *testing.T) {
	t.Parallel()
	for _, value := range []string{
		"not-a-digest",
		"sha256:abc",
		"sha256:" + strings.Repeat("g", 64),
		"sha256:" + strings.Repeat("A", 64),
		"unknown:" + strings.Repeat("a", 64),
	} {
		for _, field := range []string{"digest", "events[0].digest", "events[0].configDigest"} {
			t.Run(field+"/"+value, func(t *testing.T) {
				var data []byte
				deployed := DeployedPackage{}
				switch field {
				case "digest":
					data = fmt.Appendf(nil, `{"digest":%q}`, value)
					deployed.Digest = digest.Digest(value)
				case "events[0].digest":
					data = fmt.Appendf(nil, `{"events":[{"digest":%q}]}`, value)
					deployed.Events = []PackageEvent{{Digest: digest.Digest(value)}}
				case "events[0].configDigest":
					data = fmt.Appendf(nil, `{"events":[{"configDigest":%q}]}`, value)
					deployed.Events = []PackageEvent{{ConfigDigest: digest.Digest(value)}}
				}
				var decoded DeployedPackage
				require.ErrorContains(t, json.Unmarshal(data, &decoded), field)
				_, err := json.Marshal(deployed)
				require.ErrorContains(t, err, field)
			})
		}
	}
}

func TestNewDeployedPackageValidatesDigest(t *testing.T) {
	t.Parallel()
	definition := api.Package{Metadata: api.PackageMetadata{Name: "test"}}
	for _, value := range []digest.Digest{"", digest.FromString("manifest"), "sha256:invalid"} {
		deployed, err := NewDeployedPackage(definition, value, "", nil, 1)
		if value == "sha256:invalid" {
			require.ErrorContains(t, err, "invalid deployed package digest")
			require.Nil(t, deployed)
		} else {
			require.NoError(t, err)
			require.Equal(t, value, deployed.Digest)
		}
	}
	_, err := NewDeployedPackage(definition, "", "", nil, 1, func(d *DeployedPackage) {
		d.Digest = "invalid"
	})
	require.ErrorContains(t, err, "invalid deployed package digest")
}
