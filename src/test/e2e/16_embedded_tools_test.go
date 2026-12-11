// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package test

import (
	"debug/buildinfo"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

	t.Run("Syft reports its compiled module version", func(t *testing.T) {
		t.Parallel()
		info, err := buildinfo.ReadFile(e2e.ZarfBinPath)
		require.NoError(t, err)

		for _, dep := range info.Deps {
			if dep.Path != "github.com/anchore/syft" {
				continue
			}
			if dep.Replace != nil {
				dep = dep.Replace
			}

			stdout, stderr, err := e2e.Zarf(t, "tools", "syft", "version", "-o", "json")
			require.NoError(t, err, "%s", stderr)
			var reported struct {
				Version string `json:"version"`
			}
			require.NoError(t, json.Unmarshal([]byte(stdout), &reported))
			require.Equal(t, dep.Version, reported.Version)
			return
		}
		t.Fatal("Zarf binary does not contain Syft module metadata")
	})

	t.Run("registry and archiver report their compiled module versions", func(t *testing.T) {
		t.Parallel()
		info, err := buildinfo.ReadFile(e2e.ZarfBinPath)
		require.NoError(t, err)
		versions := make(map[string]string, len(info.Deps))
		for _, dep := range info.Deps {
			modulePath := dep.Path
			if dep.Replace != nil {
				dep = dep.Replace
			}
			versions[modulePath] = dep.Version
		}

		for _, tc := range []struct {
			tool   string
			module string
			prefix string
		}{
			{"registry", "github.com/google/go-containerregistry", ""},
			{"archiver", "github.com/mholt/archives", "mholt/archives "},
		} {
			t.Run(tc.tool, func(t *testing.T) {
				version, exists := versions[tc.module]
				require.True(t, exists, "binary has no metadata for %s", tc.module)
				if version == "" {
					t.Skipf("module %s has no recorded version", tc.module)
				}
				stdout, stderr, err := e2e.Zarf(t, "tools", tc.tool, "version")
				require.NoError(t, err, "%s", stderr)
				output := stdout
				if tc.tool == "archiver" {
					output = stderr // The version subcommand writes through Cobra's error stream.
				}
				lines := strings.Split(output, "\n")
				for i, line := range lines {
					lines[i] = strings.Join(strings.Fields(line), " ")
				}
				require.Contains(t, lines, tc.prefix+version)
			})
		}
	})

	t.Run("yq keeps deprecated flag warnings out of JSON", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "tools", "yq", "eval", "-n", "-j", ".answer = 42")
		require.NoError(t, err, "%s", stderr)
		require.JSONEq(t, `{"answer":42}`, stdout)
		require.Contains(t, stderr, "Flag --tojson has been deprecated")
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

	t.Run("other embedded tools run with native arguments", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"tools", "helm", "version", "--short"}, "v4."},
			{[]string{"tools", "helm", "list", "-l", "app=demo", "--help"}, "--selector"},
			{[]string{"tools", "monitor", "version", "--short"}, "Version"},
			{[]string{"tools", "k9s", "--help"}, "--namespace"},
			{[]string{"tools", "yq", "-n", ".answer = 42"}, "answer: 42"},
		} {
			stdout, stderr, err := e2e.Zarf(t, append([]string{"--no-color"}, tc.args...)...)
			require.NoError(t, err, "%v: %s", tc.args, stderr)
			require.Contains(t, stdout, tc.want)
			require.Contains(t, stderr, "Remove these flags: --no-color")
		}
	})

	t.Run("top-level help reaches the native tool", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := e2e.Zarf(t, "help", "tools", "kubectl", "version")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "Print the client and server version information")
		require.Contains(t, stdout, "--client")
	})

	t.Run("completion reaches the native tool", func(t *testing.T) {
		t.Parallel()
		for _, request := range []string{"__complete", "__completeNoDesc"} {
			stdout, stderr, err := e2e.Zarf(t, request, "tools", "kubectl", "version", "--cl")
			require.NoError(t, err, "%s", stderr)
			require.Contains(t, stdout, "--client")
			require.Contains(t, stdout, ":4")
		}
		stdout, stderr, err := e2e.Zarf(t, "__completeNoDesc", "help", "tools", "kubectl", "ver")
		require.NoError(t, err, "%s", stderr)
		require.Contains(t, stdout, "version\n")
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"tools", "helm", "list", "--sel"}, "--selector\n"},
			{[]string{"tools", "monitor", "v"}, "version\n"},
			{[]string{"tools", "sbom", "conv"}, "convert\n"},
			{[]string{"tools", "yq", "--input-f"}, "--input-format\n"},
		} {
			stdout, stderr, err := e2e.Zarf(t, append([]string{"__completeNoDesc"}, tc.args...)...)
			require.NoError(t, err, "%v: %s", tc.args, stderr)
			require.Contains(t, stdout, tc.want)
			require.NotContains(t, stdout, "--no-color")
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
