// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package test provides e2e tests for Zarf.
package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHelmSkipCRDs(t *testing.T) {
	dir := t.TempDir()
	chartPath := filepath.Join("src", "test", "packages", "36-health-check-crd", "crd-chart")
	require.NoError(t, os.CopyFS(filepath.Join(dir, "chart"), os.DirFS(chartPath)))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "component.yaml"), []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: crd-chart
component:
  charts:
    - name: crd-chart
      namespace: default
      local:
        path: chart
      skipCRDs: true
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: helm-skip-crds
components:
  - name: include
    import:
      local:
        - path: component.yaml
    charts:
      - name: crd-chart
        skipCRDs: false
  - name: skip
    import:
      local:
        - path: component.yaml
`), 0o600))

	out, stderr, err := e2e.Zarf(t, "package", "create", dir, "-o", dir, "--skip-sbom", "--confirm")
	require.NoError(t, err, "%s\n%s", out, stderr)
	pkg := filepath.Join(dir, fmt.Sprintf("zarf-package-helm-skip-crds-%s.tar.zst", e2e.Arch))

	out, stderr, err = e2e.Zarf(t, "package", "inspect", "manifests", pkg, "--components", "include")
	require.NoError(t, err, stderr)
	require.Contains(t, out, "kind: CustomResourceDefinition")

	out, stderr, err = e2e.Zarf(t, "package", "inspect", "manifests", pkg, "--components", "skip")
	require.NoError(t, err, stderr)
	require.NotContains(t, out, "kind: CustomResourceDefinition")
}

func TestReleaseHistoryHelm(t *testing.T) {
	outputPath := t.TempDir()
	localTgzChartPath := filepath.Join("src", "test", "packages", "25-helm-release-history")
	_, _, err := e2e.Zarf(t, "package", "create", localTgzChartPath, "-o", outputPath, "--confirm")
	require.NoError(t, err)

	packagePath := filepath.Join(outputPath, fmt.Sprintf("zarf-package-helm-release-history-%s-0.0.1.tar.zst", e2e.Arch))
	for range 20 {
		_, _, err = e2e.Zarf(t, "package", "deploy", packagePath, "--confirm")
		require.NoError(t, err)
	}

	stdout, _, err := e2e.Zarf(t, "tools", "helm", "history", "-n", "helm-release-history", "chart")
	require.NoError(t, err)
	out := strings.TrimSpace(stdout)
	count := len(strings.Split(out, "\n"))
	require.Equal(t, 11, count)

	_, _, err = e2e.Zarf(t, "package", "remove", packagePath, "--confirm")
	require.NoError(t, err)
}

func TestHelmChartsExample(t *testing.T) {
	t.Log("E2E: Helm chart example")
	tmpdir := t.TempDir()

	// Create a package that has a tarball as a local chart
	localTgzChartPath := filepath.Join("src", "test", "packages", "25-local-tgz-chart")
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", localTgzChartPath, "--tmpdir", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)
	defer e2e.CleanFiles(t, fmt.Sprintf("zarf-package-helm-charts-local-tgz-%s-0.0.1.tar.zst", e2e.Arch))

	// Create a package that needs dependencies
	chartDepsPath := filepath.Join("src", "test", "packages", "25-chart-deps")
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", chartDepsPath, "--tmpdir", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)
	require.FileExists(t, filepath.Join(chartDepsPath, "parent-chart", "charts", "gitlab-runner-0.55.0.tgz"))

	// Create a package with a chart name that doesn't exist in a repo
	evilChartLookupPath := filepath.Join("src", "test", "packages", "25-evil-chart-lookup")
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", evilChartLookupPath, "--tmpdir", tmpdir, "--confirm")
	require.Error(t, err, stdOut, stdErr)
	require.Contains(t, stdErr, "chart \"asdf\" version \"6.4.0\" not found")

	// Create a test package (with a registry override (host+subpath to host+subpath) to test that as well)
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", "examples/helm-charts", "-o", tmpdir, "--registry-override", "ghcr.io/stefanprodan=docker.io/stefanprodan", "--tmpdir", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// Create a test package (with a registry override (host to host+subpath) to test that as well)
	// expect to fail as ghcr.io is overridden and the expected final image doesn't exist but the override works well based on the error message in the output
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", "examples/helm-charts", "-o", tmpdir, "--registry-override", "ghcr.io=localhost:555/noway", "--tmpdir", tmpdir, "--confirm")
	require.Error(t, err, stdOut, stdErr)
	require.Contains(t, string(stdErr), "localhost:555/noway")

	// Create a test package (with a registry override (host+subpath to host) to test that as well)
	// works same as the above failing test
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", "examples/helm-charts", "-o", tmpdir, "--registry-override", "ghcr.io/stefanprodan=localhost:555", "--tmpdir", tmpdir, "--confirm")
	require.Error(t, err, stdOut, stdErr)
	require.Contains(t, string(stdErr), "localhost:555")

	// Create the package (with a registry override (host to host) to test that as well)
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", "examples/helm-charts", "-o", tmpdir, "--registry-override", "ghcr.io=docker.io", "--tmpdir", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// Deploy the example package.
	helmChartsPkg := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-helm-charts-%s-0.0.1.tar.zst", e2e.Arch))
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", helmChartsPkg, "--confirm")
	require.NoError(t, err, stdOut, stdErr)
	require.Contains(t, stdOut, "registryOverrides", "registry overrides was not saved to build data")
	require.Contains(t, stdOut, "docker.io", "docker.io not found in registry overrides")

	// Remove the example package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "helm-charts", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
}

func TestHelmServerSideApply(t *testing.T) {
	t.Log("E2E: Helm server-side apply")
	tmpdir := t.TempDir()

	helmSSAPath := filepath.Join("src", "test", "packages", "25-helm-ssa")
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", helmSSAPath, "-o", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// Deploy the package
	packagePath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-helm-charts-ssa-%s.tar.zst", e2e.Arch))
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", packagePath, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// Verify configmap-with-ssa was deployed with server-side apply
	stdOut, _, err = e2e.Zarf(t, "tools", "helm", "get", "metadata", "configmap-with-ssa", "-n", "configmap-with-ssa")
	require.NoError(t, err, "unable to get helm metadata for configmap-with-ssa")
	require.Contains(t, stdOut, "APPLY_METHOD: server-side apply")

	// Verify configmap-without-ssa was deployed with client-side apply
	stdOut, _, err = e2e.Zarf(t, "tools", "helm", "get", "metadata", "configmap-without-ssa", "-n", "configmap-without-ssa")
	require.NoError(t, err, "unable to get helm metadata for configmap-without-ssa")
	require.Contains(t, stdOut, "APPLY_METHOD: client-side apply")

	// Verify manifest-with-ssa was deployed with server-side apply
	stdOut, _, err = e2e.Zarf(t, "tools", "helm", "get", "metadata", "zarf-71016e23f48837b03b2b97da9d8431281380c50c", "-n", "manifest-with-ssa")
	require.NoError(t, err, "unable to get helm metadata for configmap-with-ssa")
	require.Contains(t, stdOut, "APPLY_METHOD: server-side apply")

	// Verify manifest-without-ssa was deployed with client side apply
	stdOut, _, err = e2e.Zarf(t, "tools", "helm", "get", "metadata", "zarf-36ee54b64d04b2baf257eb9c2cd8208be817ab10", "-n", "manifest-without-ssa")
	require.NoError(t, err, "unable to get helm metadata for configmap-without-ssa")
	require.Contains(t, stdOut, "APPLY_METHOD: client-side apply")

	// Verify the field manager is "zarf" for SSA-deployed resources
	kubectlOut, _, err := e2e.Kubectl(t, "get", "configmap", "configmap-with-ssa-config", "-n", "configmap-with-ssa", "-o", "jsonpath={.metadata.managedFields[*].manager}")
	require.NoError(t, err, "unable to get managedFields for configmap-with-ssa-config")
	require.Contains(t, kubectlOut, "zarf")

	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "helm-charts-ssa", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
}

func TestHelmExampleWithOverrides(t *testing.T) {
	// Cannot use t.Parallel() here because of the Setenv
	t.Log("E2E: Helm chart with overrides")
	tmpdir := t.TempDir()

	// Create a test package (with multiple overrides set from an environment variable)
	// This should fail but validates that the environment variable is correctly parsed
	t.Setenv("ZARF_PACKAGE_CREATE_REGISTRY_OVERRIDE", "ghcr.io=localhost:555/noway,docker.io=local-proxy/registry-1.docker.io")
	defer t.Setenv("ZARF_PACKAGE_CREATE_REGISTRY_OVERRIDE", "")
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", "examples/helm-charts", "-o", tmpdir, "--tmpdir", tmpdir, "--confirm")
	require.Error(t, err, stdOut, stdErr)
	require.Contains(t, string(stdErr), "localhost:555/noway")
}

func TestHelmEscaping(t *testing.T) {
	t.Log("E2E: Helm chart escaping")

	// Create the package.
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", "src/test/packages/25-evil-templates/", "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	path := fmt.Sprintf("zarf-package-evil-templates-%s.tar.zst", e2e.Arch)

	// Deploy the package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", path, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// Verify the configmap was deployed, escaped, and contains all of its data
	kubectlOut, kubectlErr, err := e2e.Kubectl(t, "-n", "default", "describe", "cm", "dont-template-me")
	require.NoError(t, err, kubectlOut, kubectlErr, "unable to describe configmap")
	require.Contains(t, kubectlOut, `alert: OOMKilled {{ "{{ \"random.Values\" }}" }}`)
	require.Contains(t, kubectlOut, "backtick1: \"content with backticks `some random things`\"")
	require.Contains(t, kubectlOut, "backtick2: \"nested templating with backticks {{` random.Values `}}\"")
	require.Contains(t, kubectlOut, `description: Pod {{$labels.pod}} in {{$labels.namespace}} got OOMKilled`)
	require.Contains(t, kubectlOut, `TG9yZW0gaXBzdW0gZG9sb3Igc2l0IGFtZXQsIGNvbnNlY3RldHVyIG`)

	// Remove the package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "evil-templates", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
}

func TestHelmUninstallRollback(t *testing.T) {
	t.Log("E2E: Helm Uninstall and Rollback")

	tmpdir := t.TempDir()

	// Create the good dos-games package.
	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", "examples/dos-games", "-o", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	packageName := fmt.Sprintf("zarf-package-dos-games-%s-1.3.0.tar.zst", e2e.Arch)
	goodPath := filepath.Join(tmpdir, packageName)

	// Create the evil package (with the bad service).
	stdOut, stdErr, err = e2e.Zarf(t, "package", "create", "src/test/packages/25-evil-dos-games/", "-o", tmpdir, "--skip-sbom", "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	evilName := fmt.Sprintf("zarf-package-dos-games-%s.tar.zst", e2e.Arch)
	evilPath := filepath.Join(tmpdir, evilName)

	// Deploy the evil package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", evilPath, "--timeout", "10s", "--confirm")
	require.Error(t, err, stdOut, stdErr)

	// Ensure this leaves behind a dos-games chart.
	// We do not want to uninstall charts that had failed installs/upgrades
	// to prevent unintentional deletion and/or data loss in production environments.
	// https://github.com/zarf-dev/zarf/issues/2455
	helmOut, _, err := e2e.Zarf(t, "tools", "helm", "list", "-n", "dos-games")
	require.NoError(t, err)
	require.Contains(t, helmOut, "zarf-f53a99d4a4dd9a3575bedf59cd42d48d751ae866")

	// Deploy the good package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", goodPath, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// Ensure this upgrades/fixes the dos-games chart.
	helmOut, _, err = e2e.Zarf(t, "tools", "helm", "list", "-n", "dos-games")
	require.NoError(t, err)
	require.Contains(t, helmOut, "zarf-f53a99d4a4dd9a3575bedf59cd42d48d751ae866")

	// Deploy the evil package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", evilPath, "--timeout", "10s", "--confirm")
	require.Error(t, err, stdOut, stdErr)

	// Ensure that we rollback properly
	helmOut, _, err = e2e.Zarf(t, "tools", "helm", "history", "-n", "dos-games", "zarf-f53a99d4a4dd9a3575bedf59cd42d48d751ae866", "--max", "1")
	require.NoError(t, err)
	require.Contains(t, helmOut, "Rollback to 2")

	// Deploy the evil package (again to ensure we check full history)
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", evilPath, "--timeout", "10s", "--confirm")
	require.Error(t, err, stdOut, stdErr)

	// Ensure that we rollback properly
	helmOut, _, err = e2e.Zarf(t, "tools", "helm", "history", "-n", "dos-games", "zarf-f53a99d4a4dd9a3575bedf59cd42d48d751ae866", "--max", "1")
	require.NoError(t, err)
	require.Contains(t, helmOut, "Rollback to 4")

	// Remove the package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "dos-games", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
}

func TestHelmAdoption(t *testing.T) {
	t.Log("E2E: Helm Adopt existing resources")

	tmpdir := t.TempDir()
	const ns = "manifest-adoption"
	// The release name is zarf-<sha1("raw-<pkg>-<component>-<manifest>")>.
	const releaseName = "zarf-3bf0a070e0db6eba0e7e39a4e1a36caac631d957"
	adoptionPath := filepath.Join("src", "test", "packages", "25-manifest-adoption")

	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", adoptionPath, "-o", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)
	packagePath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-manifest-adoption-%s-0.0.1.tar.zst", e2e.Arch))

	// Deploy the namespaced and cluster-scoped resources manually, without Zarf
	existingResources := filepath.Join(adoptionPath, "existing-resources.yaml")
	kubectlOut, _, err := e2e.Kubectl(t, "apply", "-f", existingResources)
	require.NoError(t, err, "unable to apply", "existingResources", existingResources)
	require.Contains(t, kubectlOut, "deployment.apps/game created")
	require.Contains(t, kubectlOut, "clusterrole.rbac.authorization.k8s.io/zarf-adoption-test created")
	t.Cleanup(func() {
		_, _, err := e2e.Kubectl(t, "delete", "clusterrole", "zarf-adoption-test", "--ignore-not-found")
		require.NoError(t, err)
		_, _, err = e2e.Kubectl(t, "delete", "namespace", ns, "--ignore-not-found")
		require.NoError(t, err)
	})

	// Adopt the pre-existing resources into the cluster with Zarf
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", packagePath, "--confirm", "--take-ownership")
	require.NoError(t, err, stdOut, stdErr)

	// Ensure that this creates a Helm release adopting the existing resources
	helmOut, _, err := e2e.Zarf(t, "tools", "helm", "list", "-n", ns)
	require.NoError(t, err)
	require.Contains(t, helmOut, releaseName)

	// The namespace's pre-existing labels and annotations are preserved
	existingLabel, _, err := e2e.Kubectl(t, "get", "ns", ns, "-o=jsonpath={.metadata.labels.keep-this}")
	require.NoError(t, err)
	require.Equal(t, "label", existingLabel)
	existingAnnotation, _, err := e2e.Kubectl(t, "get", "ns", ns, "-o=jsonpath={.metadata.annotations.keep-this}")
	require.NoError(t, err)
	require.Equal(t, "annotation", existingAnnotation)

	// The cluster-scoped resource is adopted into the Helm release
	managedBy, _, err := e2e.Kubectl(t, "get", "clusterrole", "zarf-adoption-test", "-o=jsonpath={.metadata.labels.app\\.kubernetes\\.io/managed-by}")
	require.NoError(t, err)
	require.Equal(t, "Helm", managedBy)
	adoptedRelease, _, err := e2e.Kubectl(t, "get", "clusterrole", "zarf-adoption-test", "-o=jsonpath={.metadata.annotations.meta\\.helm\\.sh/release-name}")
	require.NoError(t, err)
	require.Equal(t, releaseName, adoptedRelease)

	// Remove the package.
	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "manifest-adoption", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
}

func TestHelmHooks(t *testing.T) {
	tmpdir := t.TempDir()
	packagePath := filepath.Join("src", "test", "packages", "25-helm-hooks")

	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", packagePath, "-o", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	pkgPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-helm-hooks-%s-0.1.0.tar.zst", e2e.Arch))
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", pkgPath, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	kubectlOut, _, err := e2e.Kubectl(t, "-n", "helm-hooks", "get", "configmap", "post-install-hook-config", "-o", "jsonpath={.data.message}")
	require.NoError(t, err)
	require.Equal(t, "Zarf-templated post-install hook", kubectlOut)

	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "helm-hooks", "--confirm")
	require.NoError(t, err, stdOut, stdErr)
}

func TestHelmListKinds(t *testing.T) {
	t.Log("E2E: Helm charts that render list kinds")

	tmpdir := t.TempDir()
	packagePath := filepath.Join("src", "test", "packages", "25-list-kinds")

	stdOut, stdErr, err := e2e.Zarf(t, "package", "create", packagePath, "-o", tmpdir, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	pkgPath := filepath.Join(tmpdir, fmt.Sprintf("zarf-package-list-kinds-%s-0.1.0.tar.zst", e2e.Arch))
	t.Cleanup(func() {
		_, _, err := e2e.Kubectl(t, "delete", "namespace", "list-kinds-elsewhere", "list-kinds-nested-ns", "--ignore-not-found", "--grace-period=0")
		require.NoError(t, err)
	})
	stdOut, stdErr, err = e2e.Zarf(t, "package", "deploy", pkgPath, "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// the configmaps only exist if helm accepted the list documents, and they only carry the
	// package label if zarf labeled the items rather than the list wrapping them
	kubectlOut, _, err := e2e.Kubectl(t, "-n", "list-kinds", "get", "configmaps", "-l", "zarf.dev/package=list-kinds", "-o", "jsonpath={.items[*].metadata.name}")
	require.NoError(t, err)
	require.Contains(t, kubectlOut, "list-one")
	require.Contains(t, kubectlOut, "list-two")
	require.Contains(t, kubectlOut, "generic-list-config")

	// labels the chart set on an item are kept alongside the ones zarf adds
	kubectlOut, _, err = e2e.Kubectl(t, "-n", "list-kinds", "get", "configmap", "list-two", "-o", "jsonpath={.metadata.labels.chart-owned}")
	require.NoError(t, err)
	require.Equal(t, "true", kubectlOut)

	// an item can name a namespace of its own, which zarf has to create before helm applies it
	kubectlOut, _, err = e2e.Kubectl(t, "-n", "list-kinds-elsewhere", "get", "configmap", "list-elsewhere", "-o", "jsonpath={.metadata.name}")
	require.NoError(t, err)
	require.Equal(t, "list-elsewhere", kubectlOut)

	// a namespace rendered inside a list is zarf's to own, so it carries the zarf labels
	kubectlOut, _, err = e2e.Kubectl(t, "get", "namespace", "list-kinds-nested-ns", "-o=jsonpath={.metadata.labels.app\\.kubernetes\\.io/managed-by}")
	require.NoError(t, err)
	require.Equal(t, "zarf", kubectlOut)

	stdOut, stdErr, err = e2e.Zarf(t, "package", "remove", "list-kinds", "--confirm")
	require.NoError(t, err, stdOut, stdErr)

	// zarf owns that namespace rather than helm, so removing the package leaves it behind instead
	// of taking everything living in it with it. a namespace helm deleted would still answer with
	// its name while terminating, so read the phase rather than the name
	kubectlOut, _, err = e2e.Kubectl(t, "get", "namespace", "list-kinds-nested-ns", "-o", "jsonpath={.status.phase}")
	require.NoError(t, err)
	require.Equal(t, "Active", kubectlOut)
}
