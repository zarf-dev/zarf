package helm

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/types"
	"helm.sh/helm/v4/pkg/chart/common"
	chartv2loader "helm.sh/helm/v4/pkg/chart/v2/loader"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

type webhookSelector struct {
	MatchExpressions []selectorExpr `json:"matchExpressions"`
}

type selectorExpr struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}

func TestZarfAgentWebhookSelectors(t *testing.T) {
	t.Parallel()

	for _, mutationPolicy := range []string{"all", "labeled"} {
		mutationPolicy := mutationPolicy
		t.Run(mutationPolicy, func(t *testing.T) {
			t.Parallel()

			docs := renderZarfAgentChart(t, mutationPolicy)

			var main, overrides map[string]any
			for _, doc := range docs {
				if doc.GetKind() != "MutatingWebhookConfiguration" {
					continue
				}
				switch doc.GetName() {
				case "zarf":
					main = doc.Object
				case "zarf-overrides":
					overrides = doc.Object
				}
			}

			require.NotNil(t, main, "main webhook config zarf not found")
			require.NotNil(t, overrides, "override webhook config zarf-overrides not found")

			mainWebhooks := nestedSlice(t, main, "webhooks")
			overrideWebhooks := nestedSlice(t, overrides, "webhooks")
			require.NotEmpty(t, mainWebhooks)
			require.Len(t, overrideWebhooks, 8)

			for _, raw := range mainWebhooks {
				wh := raw.(map[string]any)
				name := wh["name"].(string)
				nsSel := selectorAt(t, wh, "namespaceSelector")
				objSel := selectorAt(t, wh, "objectSelector")
				requireSelectorHasExpr(t, nsSel.MatchExpressions, selectorExpr{Key: "zarf.dev/agent", Operator: "NotIn", Values: []string{"ignore", "skip"}}, "main webhook "+name+" namespaceSelector")
				requireSelectorHasExpr(t, objSel.MatchExpressions, selectorExpr{Key: "zarf.dev/agent", Operator: "NotIn", Values: []string{"ignore", "skip"}}, "main webhook "+name+" objectSelector")
			}

			for _, raw := range overrideWebhooks {
				wh := raw.(map[string]any)
				name := wh["name"].(string)
				assert.True(t, strings.HasSuffix(name, "-override.zarf.dev"), "override webhook name %q", name)

				nsSel := selectorAt(t, wh, "namespaceSelector")
				objSel := selectorAt(t, wh, "objectSelector")

				requireSelectorHasExpr(t, nsSel.MatchExpressions, selectorExpr{Key: "zarf.dev/agent", Operator: "In", Values: []string{"ignore", "skip"}}, "override webhook "+name+" namespaceSelector")
				requireSelectorHasExpr(t, nsSel.MatchExpressions, selectorExpr{Key: "kubernetes.io/metadata.name", Operator: "NotIn", Values: []string{"kube-system"}}, "override webhook "+name+" namespaceSelector")
				requireSelectorHasExpr(t, objSel.MatchExpressions, selectorExpr{Key: "zarf.dev/agent", Operator: "In", Values: []string{"mutate"}}, "override webhook "+name+" objectSelector")

				switch name {
				case "agent-pod-override.zarf.dev":
					requireSelectorHasExpr(t, objSel.MatchExpressions, selectorExpr{Key: "svccontroller.k3s.cattle.io/svcname", Operator: "DoesNotExist"}, "pod override objectSelector")
				case "agent-argocd-repository-override.zarf.dev":
					requireSelectorHasExpr(t, objSel.MatchExpressions, selectorExpr{Key: "argocd.argoproj.io/secret-type", Operator: "In", Values: []string{"repository", "repo-creds"}}, "argocd-repository override objectSelector")
				}
			}
		})
	}
}

func renderZarfAgentChart(t *testing.T, mutationPolicy string) []*unstructured.Unstructured {
	t.Helper()

	ctx := context.Background()
	chartPath := filepath.Join("..", "..", "..", "..", "packages", "init", "v1alpha1", "zarf-agent", "chart")
	loadedChart, err := chartv2loader.Load(chartPath)
	require.NoError(t, err)

	chartValues := common.Values(loadedChart.Values)
	chartValues["mutationPolicy"] = mutationPolicy

	zarfChart := api.Chart{Name: "zarf-agent", Namespace: "zarf", ReleaseName: "zarf-agent"}
	manifest, err := TemplateChart(ctx, zarfChart, loadedChart, chartValues, "", nil, false, types.RemoteOptions{})
	require.NoError(t, err)
	return decodeManifestDocs(t, manifest)
}

func decodeManifestDocs(t *testing.T, manifest string) []*unstructured.Unstructured {
	t.Helper()
	parts := strings.Split(manifest, "\n---")
	docs := make([]*unstructured.Unstructured, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "---" {
			continue
		}
		obj := &unstructured.Unstructured{}
		err := yaml.Unmarshal([]byte(part), &obj.Object)
		require.NoError(t, err, "unmarshal rendered manifest doc")
		if obj.GetKind() == "" {
			continue
		}
		docs = append(docs, obj)
	}
	return docs
}

func nestedSlice(t *testing.T, obj map[string]any, key string) []any {
	t.Helper()
	v, ok := obj[key]
	require.True(t, ok, "missing key %s", key)
	s, ok := v.([]any)
	require.True(t, ok, "key %s not slice", key)
	return s
}

func selectorAt(t *testing.T, wh map[string]any, key string) webhookSelector {
	t.Helper()
	raw, ok := wh[key]
	require.True(t, ok, "missing selector %s", key)
	m := raw.(map[string]any)
	out := webhookSelector{}
	if exprs, ok := m["matchExpressions"]; ok {
		for _, e := range exprs.([]any) {
			em := e.(map[string]any)
			ex := selectorExpr{Key: em["key"].(string), Operator: em["operator"].(string)}
			if vals, ok := em["values"]; ok {
				for _, v := range vals.([]any) {
					ex.Values = append(ex.Values, v.(string))
				}
			}
			out.MatchExpressions = append(out.MatchExpressions, ex)
		}
	}
	return out
}

func requireSelectorHasExpr(t *testing.T, exprs []selectorExpr, want selectorExpr, context string) {
	t.Helper()
	for _, expr := range exprs {
		if expr.Key != want.Key || expr.Operator != want.Operator {
			continue
		}
		if valuesMatch(expr.Values, want.Values) {
			return
		}
	}
	require.Failf(t, "selector expression not found", "%s: want %s %s %v in %#v", context, want.Key, want.Operator, want.Values, exprs)
}

func valuesMatch(got, want []string) bool {
	if len(got) == 0 && len(want) == 0 {
		return true
	}
	gotCopy := append([]string{}, got...)
	wantCopy := append([]string{}, want...)
	slices.Sort(gotCopy)
	slices.Sort(wantCopy)
	return slices.Equal(gotCopy, wantCopy)
}
