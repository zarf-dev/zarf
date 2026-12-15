// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package hooks

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/internal/agent/http/admission"
	"github.com/zarf-dev/zarf/src/pkg/state"
	v1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// When state has no registry address (for example a git-only deployment), registry
// mutation hooks must leave resources unchanged instead of producing invalid
// registry references or rejecting admission requests.
func TestRegistryMutationHooksSkipWhenUnconfigured(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := &state.State{} // RegistryInfo.Address == ""
	c := createTestClientWithZarfState(ctx, t, s)

	mustRaw := func(v any) runtime.RawExtension {
		t.Helper()
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return runtime.RawExtension{Raw: b}
	}

	cases := []admissionTest{
		{
			name: "pod",
			admissionReq: &v1.AdmissionRequest{
				Operation: v1.Create,
				Namespace: testNamespace,
				Object: mustRaw(&corev1.Pod{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "nginx", Image: "nginx"}},
					},
				}),
			},
			code: http.StatusOK,
		},
		{
			name: "pod ephemeral containers",
			admissionReq: &v1.AdmissionRequest{
				Operation:   v1.Update,
				Namespace:   testNamespace,
				SubResource: "ephemeralcontainers",
				Object: mustRaw(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "nginx"},
					Spec: corev1.PodSpec{
						EphemeralContainers: []corev1.EphemeralContainer{{
							EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug", Image: "busybox"},
						}},
					},
				}),
			},
			code: http.StatusOK,
		},
		{
			name: "flux HelmRepository",
			admissionReq: &v1.AdmissionRequest{
				Operation: v1.Create,
				Namespace: testNamespace,
				Object: runtime.RawExtension{Raw: []byte(
					`{"spec":{"type":"oci","url":"oci://ghcr.io/stefanprodan/charts/podinfo"}}`,
				)},
			},
			code: http.StatusOK,
		},
		{
			name: "flux OCIRepository",
			admissionReq: &v1.AdmissionRequest{
				Operation: v1.Create,
				Namespace: testNamespace,
				Object: runtime.RawExtension{Raw: []byte(
					`{"spec":{"url":"oci://ghcr.io/stefanprodan/charts/podinfo","ref":{"tag":"6.9.0"}}}`,
				)},
			},
			code: http.StatusOK,
		},
	}

	hooks := map[string]http.HandlerFunc{
		"pod":                      admission.NewHandler().Serve(ctx, NewPodMutationHook(c, state.MutationPolicyAll)),
		"pod ephemeral containers": admission.NewHandler().Serve(ctx, NewPodMutationHook(c, state.MutationPolicyAll)),
		"flux HelmRepository":      admission.NewHandler().Serve(ctx, NewHelmRepositoryMutationHook(c, state.MutationPolicyAll)),
		"flux OCIRepository":       admission.NewHandler().Serve(ctx, NewOCIRepositoryMutationHook(c, state.MutationPolicyAll)),
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rr := sendAdmissionRequest(t, tc.admissionReq, hooks[tc.name])
			verifyAdmission(t, rr, tc)
		})
	}
}

// Ensure skipped hooks return no patch operations rather than an empty change.
func TestRegistryMutationHooksReturnNoPatchesWhenUnconfigured(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := createTestClientWithZarfState(ctx, t, &state.State{})
	req := &v1.AdmissionRequest{
		Operation: v1.Create,
		Namespace: testNamespace,
		Object: runtime.RawExtension{Raw: []byte(
			`{"spec":{"containers":[{"name":"nginx","image":"nginx"}]}}`,
		)},
	}
	handler := admission.NewHandler().Serve(ctx, NewPodMutationHook(c, state.MutationPolicyAll))
	rr := sendAdmissionRequest(t, req, handler)

	var review v1.AdmissionReview
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&review))
	require.NotNil(t, review.Response)
	require.True(t, review.Response.Allowed)
	require.Empty(t, review.Response.Patch)
	require.Nil(t, review.Response.PatchType)
}
