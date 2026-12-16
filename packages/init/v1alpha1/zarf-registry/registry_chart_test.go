// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zarfregistry_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/engine"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func TestRegistryCABundleChart(t *testing.T) {
	const caBundle = "-----BEGIN CERTIFICATE-----\nAQID\n-----END CERTIFICATE-----\n"

	chart, err := loader.LoadDir("chart")
	require.NoError(t, err)

	values, err := util.ToRenderValues(chart, map[string]any{
		"caBundle": caBundle,
		"secrets": map[string]any{
			"configData": map[string]any{
				"http": map[string]any{"secret": "test-secret"},
			},
			"htpasswd": "test-htpasswd",
		},
	}, common.ReleaseOptions{
		Name:      "zarf-docker-registry",
		Namespace: "zarf",
		IsInstall: true,
	}, nil)
	require.NoError(t, err)

	rendered, err := engine.Render(chart, values)
	require.NoError(t, err)

	var caConfigMap corev1.ConfigMap
	require.NoError(t, yaml.UnmarshalStrict(
		[]byte(rendered["docker-registry/templates/configmap.yaml"]), &caConfigMap,
	))
	require.Equal(t, "zarf-docker-registry-ca-bundle", caConfigMap.Name)
	require.Equal(t, caBundle, caConfigMap.Data["ca-certificates.crt"])

	var deployment appsv1.Deployment
	require.NoError(t, yaml.UnmarshalStrict(
		[]byte(rendered["docker-registry/templates/deployment.yaml"]), &deployment,
	))
	require.Equal(t, "zarf-docker-registry", deployment.Name)

	var foundVolume, foundMount bool
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		if volume.Name == caConfigMap.Name {
			require.NotNil(t, volume.ConfigMap)
			require.Equal(t, caConfigMap.Name, volume.ConfigMap.Name)
			foundVolume = true
		}
	}
	for _, container := range deployment.Spec.Template.Spec.Containers {
		for _, mount := range container.VolumeMounts {
			if mount.Name == caConfigMap.Name {
				require.Equal(t, "/etc/ssl/certs/ca-certificates.crt", mount.MountPath)
				require.Equal(t, "ca-certificates.crt", mount.SubPath)
				require.True(t, mount.ReadOnly)
				foundMount = true
			}
		}
	}
	require.True(t, foundVolume, "CA ConfigMap volume was not rendered")
	require.True(t, foundMount, "CA ConfigMap mount was not rendered")
}
