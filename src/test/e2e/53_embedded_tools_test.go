// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedToolRoots(t *testing.T) {
	t.Parallel()

	t.Run("Syft describes its configuration", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "tools", "sbom", "config")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "parallelism:")
	})

	t.Run("kubectl help shows native flags", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "tools", "k", "get", "pods", "-l", "app=demo", "--help")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "zarf tools kubectl get")
		require.Contains(t, stdout, "--selector")
		require.NotContains(t, stdout, "--no-color")
		require.NotContains(t, stderr, "Zarf global flags are deprecated and ignored")
	})

	t.Run("kubectl rejects Zarf flags after the prefix", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"tools", "--no-color", "kubectl", "version", "--client"},
			{"--log-level", "debug", "tools", "--no-color", "kubectl", "version", "--client"},
			{"tools", "kubectl", "version", "--client", "--no-color"},
		} {
			_, stderr, err := e2e.Zarf(t, args...)
			require.Error(t, err, "%q", args)
			require.Contains(t, stderr, "unknown flag: --no-color", "%q", args)
		}
	})

	t.Run("leading log shorthand and native selector are parsed separately", func(t *testing.T) {
		t.Parallel()

		selectors := make(chan string, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			var body string
			switch r.URL.Path {
			case "/api":
				body = `{"kind":"APIVersions","versions":["v1"]}`
			case "/apis":
				body = `{"kind":"APIGroupList","groups":[]}`
			case "/api/v1":
				body = `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","singularName":"pod","namespaced":true,"kind":"Pod","verbs":["list"]}]}`
			case "/api/v1/namespaces/default/pods":
				select {
				case selectors <- r.URL.Query().Get("labelSelector"):
				default:
				}
				body = `{"apiVersion":"v1","kind":"PodList","items":[]}`
			default:
				http.NotFound(w, r)
				return
			}
			if _, err := io.WriteString(w, body); err != nil {
				t.Error(err)
			}
		}))
		t.Cleanup(server.Close)
		kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
		require.NoError(t, os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\n"), 0o600))

		stdout, stderr, err := e2e.Zarf(t, "-l", "debug", "--no-color", "tools", "kubectl",
			"get", "pods", "-l", "app=demo", "--server", server.URL, "--kubeconfig", kubeconfig, "-o", "json")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stderr, "Warning: Zarf global flags are deprecated and ignored for embedded tools. Remove these flags: --log-level, --no-color")
		require.NotContains(t, stdout, "Zarf global flags are deprecated and ignored")
		require.Contains(t, stdout, `"items": []`)
		select {
		case selector := <-selectors:
			require.Equal(t, "app=demo", selector)
		default:
			t.Fatal("kubectl did not request the pod list")
		}
	})

	t.Run("Zarf tool retains Zarf flags", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "--no-color", "tools", "download-init", "--help")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "--architecture")
		require.Contains(t, stdout, "--no-color")
	})
}
