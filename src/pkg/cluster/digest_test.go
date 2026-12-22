// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cluster

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/state"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDeployedPackageSecretDigests(t *testing.T) {
	t.Parallel()
	valid := digest.FromString("manifest")
	for _, compressed := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			json string
			want digest.Digest
			err  string
		}{
			{name: "legacy", json: `{}`},
			{name: "empty", json: `{"digest":""}`},
			{name: "valid", json: fmt.Sprintf(`{"digest":%q}`, valid), want: valid},
			{name: "invalid", json: `{"digest":"sha256:bad"}`, err: "invalid deployed package digest"},
			{name: "invalid event", json: `{"events":[{"digest":"sha256:bad"}]}`, err: "events[0].digest"},
			{name: "invalid config", json: `{"events":[{"configDigest":"sha256:bad"}]}`, err: "events[0].configDigest"},
		} {
			t.Run(fmt.Sprintf("%s/gzip=%t", tc.name, compressed), func(t *testing.T) {
				data := []byte(tc.json)
				annotations := map[string]string{}
				if compressed {
					var buf bytes.Buffer
					writer := gzip.NewWriter(&buf)
					_, err := writer.Write(data)
					require.NoError(t, err)
					require.NoError(t, writer.Close())
					data = buf.Bytes()
					annotations[packageCompressionFormatAnnotation] = "gzip"
				}
				secret := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name: "zarf-package-test", Namespace: state.ZarfNamespaceName,
						Labels: map[string]string{state.ZarfPackageInfoLabel: "test"}, Annotations: annotations,
					},
					Data: map[string][]byte{"data": data},
				}
				c := &Cluster{Clientset: fake.NewClientset(secret)}
				loaded, err := c.GetDeployedPackage(t.Context(), "test")
				listed, listErr := c.GetDeployedZarfPackages(t.Context())
				if tc.err != "" {
					require.ErrorContains(t, err, tc.err)
					require.ErrorContains(t, listErr, tc.err)
					require.Nil(t, loaded)
					require.Nil(t, listed)
					return
				}
				require.NoError(t, err)
				require.NoError(t, listErr)
				require.Equal(t, tc.want, loaded.Digest)
				require.Len(t, listed, 1)
				require.Equal(t, tc.want, listed[0].Digest)
			})
		}
	}
}

func TestStoreDeployedPackageRejectsInvalidDigest(t *testing.T) {
	t.Parallel()
	client := fake.NewClientset()
	c := &Cluster{Clientset: client}
	err := c.StoreDeployedPackage(t.Context(), state.DeployedPackage{Name: "test", Digest: "invalid"})
	require.ErrorContains(t, err, "invalid deployed package digest")
	require.Empty(t, client.Actions(), "invalid state must not be sent to Kubernetes")
}
