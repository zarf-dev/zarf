// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/v1/empty"
	ocilayout "github.com/google/go-containerregistry/pkg/v1/layout"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/config/lang"
	"github.com/zarf-dev/zarf/src/internal/healthchecks"
	ptmpl "github.com/zarf-dev/zarf/src/internal/packager/template"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/packager/assemble"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/packager/load"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/test/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/cli-utils/pkg/kstatus/status"
)

func TestDeploySecretSize(t *testing.T) {
	t.Parallel()
	large := deploymentStateText(1_100_000)
	medium := deploymentStateText(600_000)
	for _, tt := range []struct {
		name          string
		apiVersion    string
		description   string
		defaultValues value.Values
		opts          DeployOptions
		wantError     bool
	}{
		{name: "legacy compressed over limit", description: large, wantError: true},
		{name: "alpha compressed over limit", apiVersion: v1alpha1.APIVersion, description: large, wantError: true},
		{name: "compressible definition", apiVersion: v1alpha1.APIVersion, description: strings.Repeat("a", 2_000_000)},
		{name: "compressible JSON escaping", apiVersion: v1alpha1.APIVersion, description: strings.Repeat("&", 180_000)},
		{name: "beta compatibility copy", apiVersion: v1beta1.APIVersion, description: medium, wantError: true},
		{name: "values overrides", apiVersion: v1beta1.APIVersion, opts: DeployOptions{Values: value.Values{"input": large}}, wantError: true},
		{name: "chart values overrides", opts: DeployOptions{ValuesOverridesMap: ValuesOverrides{"local": {"chart": value.Values{"input": large}}}}, wantError: true},
		{name: "variable overrides", opts: DeployOptions{SetVariables: map[string]string{"INPUT": large}}, wantError: true},
		{name: "definition and values combined", apiVersion: v1alpha1.APIVersion, description: medium, opts: DeployOptions{Values: value.Values{"input": medium}}, wantError: true},
		{name: "compressible values overrides", apiVersion: v1beta1.APIVersion, opts: DeployOptions{Values: value.Values{"input": strings.Repeat("a", 2_000_000)}}},
		{name: "package default values are not saved", apiVersion: v1beta1.APIVersion, defaultValues: value.Values{"input": large}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			marker := filepath.Join(t.TempDir(), "deployed")
			pkg := api.Package{
				APIVersion: tt.apiVersion,
				Kind:       api.ZarfPackageConfig,
				Metadata:   api.PackageMetadata{Name: "oversized", Description: tt.description},
				Components: []api.Component{{Name: "local", Actions: api.ComponentActions{OnDeploy: api.ActionSet{
					Before: []api.Action{{Cmd: fmt.Sprintf("touch %q", marker)}},
				}}}},
			}
			pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(t.TempDir()), Values: tt.defaultValues}, assemble.AssembleOptions{SkipSBOM: true})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

			_, err = Deploy(ctx, pkgLayout, tt.opts)
			if tt.wantError {
				require.ErrorContains(t, err, "1048576-byte Secret data limit")
				require.NoFileExists(t, marker, "size validation must precede even local components")
				return
			}
			require.NoError(t, err)
			require.FileExists(t, marker)
		})
	}
}

func TestDeployLeavesComponentSelectionToCaller(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	pkg := api.Package{
		APIVersion: v1alpha1.APIVersion,
		Kind:       api.ZarfPackageConfig,
		Metadata:   api.PackageMetadata{Name: "non-interactive"},
		Components: []api.Component{
			{Name: "component-a", Group: "group"},
			{Name: "component-b", Group: "group"},
		},
	}
	pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	result, err := Deploy(ctx, pkgLayout, DeployOptions{IsInteractive: true})
	require.NoError(t, err)
	require.Equal(t, []string{"component-a", "component-b"}, []string{result.DeployedComponents[0].Name, result.DeployedComponents[1].Name})

	require.NoError(t, pkgLayout.Filter(filters.ForDeploy(" COMPONENT-B,component-b ")))
	result, err = Deploy(ctx, pkgLayout, DeployOptions{IsInteractive: true})
	require.NoError(t, err)
	require.Len(t, result.DeployedComponents, 1)
	require.Equal(t, "component-b", result.DeployedComponents[0].Name)
	selectors, applied := pkgLayout.Definition().ComponentSelectors()
	require.True(t, applied)
	require.Equal(t, []string{"component-b", "component-b"}, selectors)
}

func TestPrepareDeploymentStateCreatesNamespaceBeforePackageSecret(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	clientset := fake.NewClientset()
	var appliedResources []string
	clientset.PrependReactor("patch", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		appliedResources = append(appliedResources, "namespace")
		return false, nil, nil
	})
	clientset.PrependReactor("patch", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		appliedResources = append(appliedResources, "secret")
		return false, nil, nil
	})

	pkg := api.Package{
		APIVersion: v1beta1.APIVersion,
		Kind:       api.ZarfPackageConfig,
		Metadata:   api.PackageMetadata{Name: "connected"},
	}
	pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	d := deployer{c: &cluster.Cluster{Clientset: clientset}}
	err = d.prepareDeploymentState(ctx, pkgLayout, DeployOptions{
		Connectivity: state.PackageConnectivityConnected,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"namespace", "secret"}, appliedResources)
}

func TestPrepareDeploymentStateAppliesConnectedRegistryOverride(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	clientset := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: state.ZarfNamespaceName}})
	pkg := api.Package{
		APIVersion: v1beta1.APIVersion,
		Kind:       api.ZarfPackageConfig,
		Metadata:   api.PackageMetadata{Name: "connected-registry"},
	}
	pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	d := deployer{
		c: &cluster.Cluster{Clientset: clientset},
		s: &state.State{RegistryInfo: state.RegistryInfo{Address: "cluster-registry.example.com"}},
	}
	err = d.prepareDeploymentState(ctx, pkgLayout, DeployOptions{
		Connectivity: state.PackageConnectivityConnected,
		RegistryInfo: state.RegistryInfo{Address: "override-registry.example.com"},
	})
	require.NoError(t, err)
	require.Equal(t, "override-registry.example.com", d.s.RegistryInfo.Address)
}

func TestPrepareDeploymentStatePreservesConnectedTemplateReferences(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	pkgLayout := loadTestPackageLayout(t, []v1alpha1.ZarfComponent{{
		Name:   "application",
		Images: []string{"example.com/application:latest"},
		Repos:  []string{"https://example.com/application.git"},
	}})
	c := &cluster.Cluster{Clientset: fake.NewClientset()}
	d := deployer{c: c}
	require.NoError(t, d.prepareDeploymentState(ctx, pkgLayout, DeployOptions{Connectivity: state.PackageConnectivityConnected}))

	active := pkgLayout.Definition()
	require.Len(t, active.Components[0].Images, 1)
	require.Len(t, active.Components[0].Repositories, 1)
	saved, err := c.GetDeployedPackage(ctx, active.Metadata.Name)
	require.NoError(t, err)
	recorded, err := saved.Definition()
	require.NoError(t, err)
	require.Len(t, recorded.Components, 1)
	require.Empty(t, recorded.Components[0].Images)
	require.Empty(t, recorded.Components[0].Repositories)
}

func TestDeployVariablesByAPIVersion(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		apiVersion string
		kind       api.PackageKind
		variables  map[string]string
		values     value.Values
		wantError  bool
	}{
		{name: "legacy", variables: map[string]string{"INPUT": "supplied"}},
		{name: "alpha", apiVersion: v1alpha1.APIVersion, variables: map[string]string{"INPUT": "supplied"}},
		{name: "beta without variables", apiVersion: v1beta1.APIVersion},
		{name: "beta empty variables", apiVersion: v1beta1.APIVersion, variables: map[string]string{}},
		{name: "beta variables", apiVersion: v1beta1.APIVersion, variables: map[string]string{"INPUT": "supplied"}, wantError: true},
		{name: "beta empty variable value", apiVersion: v1beta1.APIVersion, variables: map[string]string{"INPUT": ""}, wantError: true},
		{name: "beta init variables", apiVersion: v1beta1.APIVersion, kind: api.ZarfInitConfig, variables: map[string]string{"INPUT": "supplied"}, wantError: true},
		{name: "beta values", apiVersion: v1beta1.APIVersion, values: value.Values{"input": "supplied"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			kind := tt.kind
			if kind == "" {
				kind = api.ZarfPackageConfig
			}
			pkg := api.Package{
				APIVersion: tt.apiVersion,
				Kind:       kind,
				Metadata:   api.PackageMetadata{Name: "deploy-variables"},
			}
			pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

			result, err := Deploy(ctx, pkgLayout, DeployOptions{SetVariables: tt.variables, Values: tt.values})
			if tt.wantError {
				require.ErrorContains(t, err, "variables are not supported in v1beta1 packages")
				require.ErrorContains(t, err, "use package values instead")
				return
			}
			require.NoError(t, err)
			if tt.values != nil {
				require.Equal(t, tt.values, result.Values)
			}
		})
	}
}

func TestDeploySuccessHooksPersistStatusByAPIVersion(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		apiVersion        string
		duringHook, final state.ComponentStatus
	}{
		{v1alpha1.APIVersion, state.ComponentStatusSucceeded, state.ComponentStatusSucceeded},
		{v1beta1.APIVersion, state.ComponentStatusDeploying, state.ComponentStatusFailed},
	} {
		t.Run(tt.apiVersion, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			c := &cluster.Cluster{Clientset: fake.NewClientset()}
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				deployed, err := c.GetDeployedPackage(ctx, "success-hooks")
				if assert.NoError(t, err) {
					assert.Equal(t, tt.duringHook, deployed.DeployedComponents[0].Status) //nolint:staticcheck // Verify legacy status remains persisted.
				}
			}))
			t.Cleanup(srv.Close)
			timeout := 5
			pkg := api.Package{
				APIVersion: tt.apiVersion,
				Kind:       api.ZarfPackageConfig,
				Metadata:   api.PackageMetadata{Name: "success-hooks"},
				Components: []api.Component{{Name: "component", Actions: api.ComponentActions{OnDeploy: api.ActionSet{
					OnSuccess: []api.Action{
						{MaxTotalSeconds: &timeout, Wait: &api.ActionWait{Network: &api.ActionWaitNetwork{Protocol: "http", Address: srv.Listener.Addr().String()}}},
						{Cmd: "exit 1"},
					},
				}}}},
			}
			pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
			d := deployer{c: c, vc: ptmpl.GetZarfVariableConfig(ctx, false)}
			require.NoError(t, d.startDeploymentState(ctx, pkgLayout, DeployOptions{}))
			_, err = d.deployComponents(ctx, pkgLayout, DeployOptions{})
			require.ErrorContains(t, err, `command "exit 1" failed`)
			deployed, err := c.GetDeployedPackage(ctx, pkg.Metadata.Name)
			require.NoError(t, err)
			require.Equal(t, tt.final, deployed.DeployedComponents[0].Status) //nolint:staticcheck // Verify legacy status remains persisted.
			require.Equal(t, []state.EventOutcome{state.EventOutcomeInProgress, state.EventOutcomeFailed}, []state.EventOutcome{
				deployed.Events[0].Outcome,
				deployed.Events[1].Outcome,
			})
			require.Equal(t, state.EventTypeDeploy, deployed.DeployedComponents[0].LastEvent.Type)
			if tt.final == state.ComponentStatusFailed {
				require.Equal(t, state.EventOutcomeFailed, deployed.DeployedComponents[0].LastEvent.Outcome)
			} else {
				require.Equal(t, state.EventOutcomeSucceeded, deployed.DeployedComponents[0].LastEvent.Outcome)
			}
		})
	}
}

func TestDeployPersistsSuccessfulConfigAndRetainsItOnFailure(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	c := &cluster.Cluster{Clientset: fake.NewClientset()}
	success := api.Package{
		APIVersion: v1beta1.APIVersion,
		Kind:       api.ZarfPackageConfig,
		Metadata:   api.PackageMetadata{Name: "config-retry", Version: "1.0.0"},
		Components: []api.Component{{Name: "component"}, {Name: "unselected", Optional: true}},
	}
	successLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: success, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, successLayout.Cleanup()) })
	require.NoError(t, successLayout.Filter(filters.ForDeploy(" COMPONENT,component ")))
	require.Equal(t, []api.Component{{Name: "component"}}, successLayout.Definition().Components)

	opts := DeployOptions{
		SetVariables: map[string]string{"VARIABLE": "value"},
		Values:       value.Values{"user": "override"},
		Connectivity: state.PackageConnectivityConnected,
		Source:       "package-source",
	}
	config := state.DeployConfig{
		SetVariables:       opts.SetVariables,
		Values:             opts.Values,
		ComponentSelectors: []string{"component", "component"},
		Connectivity:       state.PackageConnectivityConnected,
	}
	d := deployer{c: c, vc: ptmpl.GetZarfVariableConfig(ctx, false), vals: value.Values{"user": "override", "package": "default"}}
	require.NoError(t, d.startDeploymentState(ctx, successLayout, opts))
	_, err = d.deployComponents(ctx, successLayout, opts)
	require.NoError(t, err)

	deployed, err := c.GetDeployedPackage(ctx, success.Metadata.Name)
	require.NoError(t, err)
	require.Equal(t, state.EventOutcomeSucceeded, deployed.Events[len(deployed.Events)-1].Outcome)
	expectedDigest, err := config.Digest()
	require.NoError(t, err)
	persistedConfig, ok := deployed.GetDeployConfig()
	require.True(t, ok)
	require.Equal(t, config, persistedConfig)
	actualDigest, err := persistedConfig.Digest()
	require.NoError(t, err)
	require.Equal(t, expectedDigest, actualDigest)
	require.Equal(t, []string{"component", "component"}, persistedConfig.ComponentSelectors)
	require.Equal(t, actualDigest, deployed.Events[0].ConfigDigest)
	require.Equal(t, actualDigest, deployed.Events[len(deployed.Events)-1].ConfigDigest)
	require.Equal(t, opts.Source, deployed.Events[0].Source)
	require.Equal(t, opts.Source, deployed.Events[len(deployed.Events)-1].Source)

	failed := success
	failed.Components = []api.Component{{Name: "component", Actions: api.ComponentActions{OnDeploy: api.ActionSet{OnSuccess: []api.Action{{Cmd: "exit 1"}}}}}}
	failedLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: failed, Resources: load.NewResourceSet(t.TempDir())}, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, failedLayout.Cleanup()) })
	require.NoError(t, failedLayout.Filter(filters.ForDeploy("component")))

	retry := deployer{c: c, vc: ptmpl.GetZarfVariableConfig(ctx, false)}
	retryOpts := DeployOptions{SetVariables: map[string]string{"VARIABLE": "changed"}, Connectivity: state.PackageConnectivityConnected}
	require.NoError(t, retry.startDeploymentState(ctx, failedLayout, retryOpts))
	_, err = retry.deployComponents(ctx, failedLayout, retryOpts)
	require.ErrorContains(t, err, `command "exit 1" failed`)

	deployed, err = c.GetDeployedPackage(ctx, success.Metadata.Name)
	require.NoError(t, err)
	require.Equal(t, state.EventOutcomeFailed, deployed.Events[len(deployed.Events)-1].Outcome)
	retainedConfig, ok := deployed.GetDeployConfig()
	require.True(t, ok)
	require.Equal(t, config, retainedConfig)
	retryConfig := config
	retryConfig.SetVariables = retryOpts.SetVariables
	retryConfig.Values = nil
	retryConfig.ComponentSelectors = []string{"component"}
	retryDigest, err := retryConfig.Digest()
	require.NoError(t, err)
	require.NotEqual(t, expectedDigest, retryDigest)
	require.Equal(t, retryDigest, deployed.Events[len(deployed.Events)-2].ConfigDigest)
	require.Equal(t, retryDigest, deployed.Events[len(deployed.Events)-1].ConfigDigest)
}

func TestDeployInitComponentServices(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name            string
		components      []api.Component
		opts            DeployOptions
		registry        bool
		agent           bool
		git             bool
		appliance       bool
		failedComponent int
	}{
		{
			name:       "renamed registry",
			components: []api.Component{{Name: "custom-registry", Service: api.Service{Name: api.ServiceRegistry}}},
			registry:   true,
		},
		{
			name: "renamed seed registry",
			components: []api.Component{
				{Name: "probe"},
				{Name: "custom-seed", Service: api.Service{Name: api.ServiceSeedRegistry}},
			},
			registry: true,
		},
		{
			name:       "renamed injector",
			components: []api.Component{{Name: "custom-injector", Service: api.Service{Name: api.ServiceInjector}}},
			registry:   true,
		},
		{
			name:       "renamed agent",
			components: []api.Component{{Name: "custom-agent", Service: api.Service{Name: api.ServiceAgent}}},
			agent:      true,
		},
		{
			name:       "renamed git server",
			components: []api.Component{{Name: "custom-git", Service: api.Service{Name: api.ServiceGitServer}}},
			git:        true,
		},
		{
			name: "legacy names without services",
			components: []api.Component{
				{Name: "zarf-registry"},
				{Name: "zarf-seed-registry"},
				{Name: "zarf-injector"},
				{Name: "zarf-agent"},
				{Name: "git-server"},
			},
		},
		{
			name:       "K3s component enables appliance cleanup",
			components: []api.Component{{Name: "k3s"}},
			appliance:  true,
		},
		{
			name: "external registry skips renamed registry services",
			components: []api.Component{
				{Name: "custom-registry", Service: api.Service{Name: api.ServiceRegistry}},
				{Name: "custom-seed", Service: api.Service{Name: api.ServiceSeedRegistry}},
				{Name: "custom-injector", Service: api.Service{Name: api.ServiceInjector}},
				{Name: "zarf-registry"},
				{Name: "custom-agent", Service: api.Service{Name: api.ServiceAgent}},
				{Name: "custom-git", Service: api.Service{Name: api.ServiceGitServer}},
			},
			opts:            DeployOptions{RegistryInfo: state.RegistryInfo{Address: "registry.example.com"}},
			registry:        true,
			agent:           true,
			git:             true,
			failedComponent: 3,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			cs := fake.NewClientset(
				&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node"}},
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: state.ZarfNamespaceName}},
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "zarf-ip-family-test", Namespace: state.ZarfNamespaceName},
					Spec:       corev1.ServiceSpec{IPFamilies: []corev1.IPFamily{corev1.IPv4Protocol}},
				},
			)
			c := &cluster.Cluster{Clientset: cs, Watcher: healthchecks.NewImmediateWatcher(status.CurrentStatus)}
			for i := range tt.components {
				tt.components[i].Manifests = []api.Manifest{{Name: "probe", Files: []string{"manifest.yaml"}}}
				tt.components[i].Actions.OnDeploy.Before = []api.Action{{Cmd: "exit 1"}}
			}
			pkg := api.Package{
				APIVersion: v1beta1.APIVersion,
				Kind:       api.ZarfInitConfig,
				Metadata:   api.PackageMetadata{Name: "service-init"},
				Components: tt.components,
			}
			dir := t.TempDir()
			require.NoError(t, layout.WritePackageDefinition(filepath.Join(dir, "zarf.yaml"), pkg))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: probe\n"), 0o600))
			loaded, err := load.Package(ctx, dir, load.PackageOptions{})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, loaded.Close()) })
			pkgLayout, err := assemble.AssemblePackage(ctx, loaded, assemble.AssembleOptions{SkipSBOM: true})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
			d := deployer{c: c, vc: ptmpl.GetZarfVariableConfig(ctx, false)}
			// Stop before installing resources so the persisted init state and skipped services
			// can be checked without a live Helm connection.
			_, err = d.deployComponents(ctx, pkgLayout, tt.opts)
			require.ErrorContains(t, err, `unable to deploy component "`+tt.components[tt.failedComponent].Name+`"`)
			require.ErrorContains(t, err, `command "exit 1" failed`)

			s, err := c.LoadState(ctx)
			require.NoError(t, err)
			require.Equal(t, tt.registry, s.RegistryInfo.IsConfigured())
			require.Equal(t, tt.agent, s.AgentInfo.IsConfigured())
			require.Equal(t, tt.git, s.GitServer.IsConfigured())
			require.Equal(t, tt.appliance, s.ZarfAppliance)
			if tt.opts.RegistryInfo.Address != "" {
				require.Equal(t, tt.opts.RegistryInfo.Address, s.RegistryInfo.Address)
			}

			_, err = cs.CoreV1().Namespaces().Get(ctx, state.ZarfNamespaceName, metav1.GetOptions{})
			require.NoError(t, err)
			deployed, err := c.GetDeployedPackage(ctx, pkg.Metadata.Name)
			require.NoError(t, err)
			require.Equal(t, 1, deployed.Generation)
			require.Equal(t, state.EventOutcomeInProgress, deployed.Events[0].Outcome)
			for _, component := range deployed.DeployedComponents {
				require.Equal(t, 1, component.ObservedGeneration)
			}
		})
	}
}

func TestVerifyPackageIsDeployableSkipsAgentCertCheckWhenAgentIsNotConfigured(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset()
	c := &cluster.Cluster{
		Clientset: cs,
		Watcher:   healthchecks.NewImmediateWatcher(status.CurrentStatus),
	}
	_, err := cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: state.ZarfNamespaceName},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, c.SaveState(ctx, &state.State{}))

	d := deployer{c: c}
	err = d.verifyPackageIsDeployable(ctx, &layout.PackageLayout{}, DeployOptions{})
	require.NoError(t, err)
}

func TestDeploySkipsValuesSchemaValidationWhenConfigured(t *testing.T) {
	ctx := testutil.TestContext(t)
	srcDir := filepath.Join("load", "testdata", "package-with-invalid-values")
	loaded, err := load.Package(ctx, srcDir, load.PackageOptions{SkipValuesSchemaValidation: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, loaded.Close()) })
	pkgLayout, err := assemble.AssemblePackage(ctx, loaded, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })

	_, err = Deploy(ctx, pkgLayout, DeployOptions{})
	require.ErrorContains(t, err, "values validation failed")

	_, err = Deploy(ctx, pkgLayout, DeployOptions{SkipValuesSchemaValidation: true})
	require.NoError(t, err)
}

func TestDeployPreservesTemplateReferencesWhenSkippingPushes(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	dir := t.TempDir()
	output := filepath.Join(t.TempDir(), "references")
	const image = "example.com/application:latest"
	const repo = "https://example.com/application.git"
	const input = `{{ $component := index .Pkg.Components 0 }}{{ index $component.Images 0 }} {{ index $component.Repos 0 }}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "references"), []byte(input), 0o600))
	pkg := api.Package{
		Kind:     api.ZarfPackageConfig,
		Metadata: api.PackageMetadata{Name: "pre-pushed-resources"},
		Components: []api.Component{{Name: "application", Files: []api.File{
			{Source: "references", Destination: output, EnableTemplating: true},
		}}},
	}
	assembled, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(dir)}, assemble.AssembleOptions{SkipSBOM: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, assembled.Cleanup()) })

	// Model a partial layout with the definition and file, but no image or repository payloads.
	pkg = assembled.Definition()
	pkg.Components[0].Images = []api.Image{{Name: image, Source: api.ImageSourceRegistryDaemonFallback}}
	pkg.Components[0].Repositories = []api.Repository{{URL: repo}}

	for _, tt := range []struct {
		name    string
		opts    DeployOptions
		yolo    bool
		init    bool
		pushErr string
	}{
		{name: "skip both", opts: DeployOptions{SkipImagePush: true, SkipRepoPush: true}},
		{name: "connected", opts: DeployOptions{Connectivity: state.PackageConnectivityConnected}},
		{name: "YOLO", yolo: true},
		{name: "skip images only", opts: DeployOptions{SkipImagePush: true}, pushErr: "unable to push the repos"},
		{name: "skip repos only", opts: DeployOptions{SkipRepoPush: true}, pushErr: "unable to push images"},
		{name: "init with external registry", init: true, opts: DeployOptions{
			SkipImagePush: true, SkipRepoPush: true, RegistryInfo: state.RegistryInfo{Address: "registry.example.com"},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pkg := pkg
			pkg.Metadata.YOLO = tt.yolo
			if tt.init {
				pkg.Kind = api.ZarfInitConfig
			}
			// A push attempt may create OCI metadata in the layout before discovering a missing image.
			layoutDir := t.TempDir()
			require.NoError(t, os.CopyFS(layoutDir, os.DirFS(assembled.DirPath())))
			require.NoError(t, layout.WritePackageDefinition(filepath.Join(layoutDir, layout.ZarfYAML), pkg))
			pkgLayout, err := layout.LoadFromDir(ctx, layoutDir, layout.PackageLayoutOptions{IsPartial: true, VerificationStrategy: layout.VerifyNever})
			require.NoError(t, err)

			switch {
			case tt.init:
				cs := fake.NewClientset(
					&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node"}},
					&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: state.ZarfNamespaceName}},
					&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: state.ZarfNamespaceName}},
					&corev1.Service{
						ObjectMeta: metav1.ObjectMeta{Name: "zarf-ip-family-test", Namespace: state.ZarfNamespaceName},
						Spec:       corev1.ServiceSpec{IPFamilies: []corev1.IPFamily{corev1.IPv4Protocol}},
					},
				)
				c := &cluster.Cluster{Clientset: cs, Watcher: healthchecks.NewImmediateWatcher(status.CurrentStatus)}
				d := deployer{c: c, vc: ptmpl.GetZarfVariableConfig(ctx, false)}
				deployed, err := d.deployComponents(ctx, pkgLayout, tt.opts)
				require.NoError(t, err)
				require.Len(t, deployed, 1)
				s, err := c.LoadState(ctx)
				require.NoError(t, err)
				require.Equal(t, tt.opts.RegistryInfo.Address, s.RegistryInfo.Address)
			case tt.pushErr == "":
				result, err := Deploy(ctx, pkgLayout, tt.opts)
				require.NoError(t, err)
				require.Len(t, result.DeployedComponents, 1)
			default:
				// The push that wasn't skipped must still run and fail for this partial layout.
				c := &cluster.Cluster{Clientset: fake.NewClientset()}
				require.NoError(t, c.SaveState(ctx, &state.State{RegistryInfo: state.RegistryInfo{Address: "example.com"}}))
				vc, err := getPopulatedVariableConfig(ctx, pkgLayout.Definition(), nil, false)
				require.NoError(t, err)
				d := deployer{c: c, vc: vc}
				opts := tt.opts
				opts.Retries = 1
				opts.PlainHTTP = true
				_, err = d.deployComponents(ctx, pkgLayout, opts)
				require.ErrorContains(t, err, tt.pushErr)
			}
			contents, err := os.ReadFile(output)
			require.NoError(t, err)
			require.Equal(t, image+" "+repo+"\n", string(contents))
			require.NoError(t, os.Remove(output))
		})
	}
}

func architectureTestLayout(t *testing.T, kind api.PackageKind, withImages bool) *layout.PackageLayout {
	t.Helper()
	component := v1alpha1.ZarfComponent{Name: "application"}
	if withImages {
		component.Images = []string{"example.com/application:latest"}
	}
	pkgLayout := loadTestPackageLayout(t, []v1alpha1.ZarfComponent{component})
	definition := pkgLayout.Definition()
	definition.Kind = kind
	definition.Metadata.Architecture = "amd64"
	require.NoError(t, layout.WritePackageDefinition(filepath.Join(pkgLayout.DirPath(), layout.ZarfYAML), definition))
	pkgLayout, err := layout.LoadFromDir(t.Context(), pkgLayout.DirPath(), layout.PackageLayoutOptions{VerificationStrategy: layout.VerifyNever})
	require.NoError(t, err)
	return pkgLayout
}

func TestVerifyClusterCompatibilityArchitectureOverride(t *testing.T) {
	tests := []struct {
		name       string
		arch       string
		skip       bool
		skipPush   bool
		noImages   bool
		noNodes    bool
		init       bool
		imageIndex string
		err        string
		warn       bool
	}{
		{name: "mismatch rejected", arch: "arm64", err: "this package architecture is amd64"},
		{name: "mismatch allowed", arch: "arm64", skip: true, warn: true},
		{name: "native deployment", arch: "amd64"},
		{name: "native deployment with override", arch: "amd64", skip: true},
		{name: "no images", arch: "arm64", noImages: true},
		{name: "no images with override", arch: "arm64", noImages: true, skip: true},
		{name: "no nodes", noNodes: true, err: lang.ErrUnableToCheckArch.Error()},
		{name: "no nodes with override", noNodes: true, skip: true, err: lang.ErrUnableToCheckArch.Error()},
		{name: "image index", arch: "arm64", imageIndex: `{"manifests":[{"mediaType":"application/vnd.oci.image.index.v1+json"}]}`},
		{name: "image index with override", arch: "arm64", skip: true, imageIndex: `{"manifests":[{"mediaType":"application/vnd.oci.image.index.v1+json"}]}`},
		{name: "malformed image layout", arch: "arm64", skip: true, imageIndex: "invalid", err: "failed to inspect package image layout"},
		{name: "skip image push ignores image layout", arch: "arm64", skipPush: true, imageIndex: "invalid"},
		{name: "init mismatch rejected when deploying bundled images", arch: "arm64", init: true, err: "this package architecture is amd64"},
		{name: "init with skip image push ignores image layout", arch: "arm64", skipPush: true, init: true, imageIndex: "invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kind := api.ZarfPackageConfig
			if tt.init {
				kind = api.ZarfInitConfig
			}
			pkgLayout := architectureTestLayout(t, kind, !tt.noImages)
			if tt.imageIndex != "" {
				require.NoError(t, os.MkdirAll(pkgLayout.GetImageDirPath(), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(pkgLayout.GetImageDirPath(), layout.IndexJSON), []byte(tt.imageIndex), 0o600))
			}
			cs := fake.NewClientset()
			if !tt.noNodes {
				_, err := cs.CoreV1().Nodes().Create(t.Context(), &corev1.Node{
					ObjectMeta: metav1.ObjectMeta{Name: "node"},
					Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{Architecture: tt.arch}},
				}, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			var output bytes.Buffer
			l, err := logger.New(logger.Config{Level: logger.Info, Format: logger.FormatJSON, Destination: logger.Destination(&output)})
			require.NoError(t, err)
			ctx := logger.WithContext(t.Context(), l)
			err = verifyClusterCompatibility(ctx, &cluster.Cluster{Clientset: cs}, pkgLayout, DeployOptions{SkipArchitectureCheck: tt.skip, SkipImagePush: tt.skipPush})
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
			} else {
				require.NoError(t, err)
			}
			if tt.noNodes {
				require.ErrorIs(t, err, lang.ErrUnableToCheckArch)
			}
			if tt.warn {
				require.Equal(t, 1, strings.Count(output.String(), "Architecture mismatch allowed."))
				require.Contains(t, output.String(), `"packageArchitecture":"amd64"`)
				require.Contains(t, output.String(), `"nodeArchitectures":["arm64"]`)
				require.Contains(t, output.String(), "not recommended for production")
			} else {
				require.NotContains(t, output.String(), "Architecture mismatch allowed.")
			}
		})
	}
}

func TestDeployRejectsArchitectureOverrideForInit(t *testing.T) {
	pkgLayout := architectureTestLayout(t, api.ZarfInitConfig, true)
	_, err := Deploy(t.Context(), pkgLayout, DeployOptions{SkipArchitectureCheck: true})
	require.ErrorContains(t, err, "skipping architecture checks is not supported for init packages")
}

func TestDeployAcceptsSkipPushOptionsForInit(t *testing.T) {
	pkgLayout := architectureTestLayout(t, api.ZarfInitConfig, false)
	_, err := Deploy(t.Context(), pkgLayout, DeployOptions{SkipImagePush: true, SkipRepoPush: true})
	require.NoError(t, err)
}

func TestDeployInitSkipsInjection(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode state.RegistryMode
		skip bool
	}{
		{name: "proxy without seed images", mode: state.RegistryModeProxy},
		{name: "nodeport without seed images", mode: state.RegistryModeNodePort},
		{name: "proxy with skip image push", mode: state.RegistryModeProxy, skip: true},
		{name: "nodeport with skip image push", mode: state.RegistryModeNodePort, skip: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			pkgLayout := loadTestPackageLayout(t, nil)
			// This deployment does not own any existing injector resources and must not clean them up.
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "injector", Namespace: state.ZarfNamespaceName}}
			cs := fake.NewClientset(pod)
			d := deployer{
				runtimeDir: pkgLayout.DirPath(),
				c:          &cluster.Cluster{Clientset: cs},
				s:          &state.State{RegistryInfo: state.RegistryInfo{RegistryMode: tt.mode, Port: 31999}},
				vc:         ptmpl.GetZarfVariableConfig(ctx, false),
			}
			component := api.Component{
				Name:    "seed",
				Service: api.Service{Name: api.ServiceSeedRegistry},
				Actions: api.ComponentActions{OnDeploy: api.ActionSet{
					After: []api.Action{{Cmd: "echo continued", SetVariables: []api.Variable{{Name: "RESULT"}}}},
				}},
			}
			if tt.skip {
				// The declared seed image is pre-staged, so its payload is absent from the layout.
				component.Images = []api.Image{{Name: "example.com/seed:latest"}}
			}
			_, err := d.deployInitComponent(ctx, pkgLayout, component, DeployOptions{SkipImagePush: tt.skip})
			require.NoError(t, err)
			require.Equal(t, "continued", d.vc.GetSetVariableMap()["RESULT"].Value)
			_, err = cs.CoreV1().Pods(pod.Namespace).Get(ctx, pod.Name, metav1.GetOptions{})
			require.NoError(t, err)
			cms, err := cs.CoreV1().ConfigMaps(state.ZarfNamespaceName).List(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			require.Empty(t, cms.Items)
		})
	}
}

func TestDeployProxyInjectorImage(t *testing.T) {
	for _, tt := range []struct {
		name, saved, requested, want string
	}{
		{name: "requires an image when none is saved"},
		{name: "reuses the saved image", saved: "example.com/injector:1", want: "example.com/injector:1"},
		{name: "uses an explicit image on first init", requested: "example.com/injector:2", want: "example.com/injector:2"},
		{name: "explicit image overrides the saved image", saved: "example.com/injector:1", requested: "example.com/injector:2", want: "example.com/injector:2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := testutil.TestContext(t)
			pkgLayout := loadTestPackageLayout(t, nil)
			const image = "example.com/seed:latest"
			imageLayout, err := ocilayout.Write(pkgLayout.GetImageDirPath(), empty.Index)
			require.NoError(t, err)
			require.NoError(t, imageLayout.AppendImage(empty.Image, ocilayout.WithAnnotations(map[string]string{ocispec.AnnotationRefName: image})))
			require.NoError(t, os.WriteFile(filepath.Join(pkgLayout.DirPath(), "zarf-injector"), []byte("injector"), 0o600))
			d := deployer{
				runtimeDir: pkgLayout.DirPath(),
				c:          &cluster.Cluster{Clientset: fake.NewClientset()},
				s: &state.State{
					RegistryInfo: state.RegistryInfo{RegistryMode: state.RegistryModeProxy},
					InjectorInfo: state.InjectorInfo{Image: tt.saved},
				},
				vc: ptmpl.GetZarfVariableConfig(ctx, false),
			}
			component := api.Component{
				Name:    "seed",
				Service: api.Service{Name: api.ServiceSeedRegistry},
				Images:  []api.Image{{Name: image}},
				Actions: api.ComponentActions{OnDeploy: api.ActionSet{Before: []api.Action{{Cmd: "exit 1"}}}},
			}
			_, err = d.deployInitComponent(ctx, pkgLayout, component, DeployOptions{InjectorImage: tt.requested})
			if tt.want == "" {
				require.ErrorContains(t, err, "injector image is required for proxy registry mode")
				return
			}
			// Stop before Helm installation and verify the injector image persisted for the chart and future re-inits.
			require.ErrorContains(t, err, `command "exit 1" failed`)
			s, err := d.c.LoadState(ctx)
			require.NoError(t, err)
			require.Equal(t, tt.want, s.InjectorInfo.Image)
		})
	}
}

func TestArchitectureOverridePreservesAgentCertificateCheck(t *testing.T) {
	pkgLayout := architectureTestLayout(t, api.ZarfPackageConfig, true)
	cs := fake.NewClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "arm64-node"},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{Architecture: "arm64"}},
	}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: state.ZarfNamespaceName}})
	c := &cluster.Cluster{Clientset: cs, Watcher: healthchecks.NewImmediateWatcher(status.CurrentStatus)}
	certs, err := pki.GeneratePKIWithOptions("agent", pki.GenerateOptions{Duration: -time.Hour})
	require.NoError(t, err)
	require.NoError(t, c.SaveState(t.Context(), &state.State{AgentInfo: state.AgentInfo{TLS: certs}}))
	d := deployer{c: c}
	err = d.verifyPackageIsDeployable(t.Context(), pkgLayout, DeployOptions{SkipArchitectureCheck: true})
	require.ErrorContains(t, err, "the Zarf agent certificate is expired")
}

func TestDeployFileTemplatesByAPIVersion(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, apiVersion, destination, expectedText string
		fail                                        bool
	}{
		{"legacy", v1alpha1.APIVersion, "###ZARF_TEMP###/zarf-injector", "supplied\n", false},
		{"beta", v1beta1.APIVersion, "{{ .Runtime.TempDir }}/zarf-injector", "###ZARF_VAR_INPUT###", false},
		{"beta failure", v1beta1.APIVersion, "{{ .Runtime.TempDir }}/zarf-injector", "###ZARF_VAR_INPUT###", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			dir := t.TempDir()
			binary := []byte{0, 1, 2, 3, 255}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "injector"), binary, 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "text"), []byte("###ZARF_VAR_INPUT###"), 0o600))
			output := t.TempDir()
			injectorLink := filepath.Join(output, "injector-link")
			observedBinary := filepath.Join(output, "observed-injector")
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				contents, err := os.ReadFile(injectorLink)
				if assert.NoError(t, err) {
					assert.NoError(t, os.WriteFile(observedBinary, contents, 0o600))
				}
			}))
			t.Cleanup(server.Close)
			timeout := 5
			pkg := api.Package{
				APIVersion: tt.apiVersion,
				Kind:       api.ZarfPackageConfig,
				Metadata:   api.PackageMetadata{Name: "file-templates"},
				Components: []api.Component{
					{Name: "files", Files: []api.File{
						{Source: "injector", Destination: tt.destination, Executable: true, Symlinks: []string{injectorLink}},
						{Source: "text", Destination: filepath.Join(output, "text")},
					}},
					{Name: "consumer", Actions: api.ComponentActions{OnDeploy: api.ActionSet{
						OnSuccess: []api.Action{{MaxTotalSeconds: &timeout, Wait: &api.ActionWait{
							Network: &api.ActionWaitNetwork{Protocol: "http", Address: server.Listener.Addr().String()},
						}}},
					}}},
				},
			}
			if tt.fail {
				pkg.Components[1].Actions.OnDeploy.OnSuccess = append(pkg.Components[1].Actions.OnDeploy.OnSuccess, api.Action{Cmd: "exit 1"})
			}
			if tt.apiVersion == v1beta1.APIVersion {
				pkg.Components[0].Files = append(pkg.Components[0].Files,
					api.File{Source: "text", Destination: "{{ .Runtime.TempDir }}/" + layout.ZarfYAML},
					api.File{Source: "text", Destination: filepath.Join(output, "###ZARF_TEMP###", "literal")},
				)
			}
			pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(dir)}, assemble.AssembleOptions{SkipSBOM: true})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
			definitionPath := filepath.Join(pkgLayout.DirPath(), layout.ZarfYAML)
			originalDefinition, err := os.ReadFile(definitionPath)
			require.NoError(t, err)
			opts := DeployOptions{}
			if tt.apiVersion == v1alpha1.APIVersion {
				opts.SetVariables = map[string]string{"INPUT": "supplied"}
			}
			_, err = Deploy(ctx, pkgLayout, opts)
			if tt.fail {
				require.ErrorContains(t, err, `command "exit 1" failed`)
			} else {
				require.NoError(t, err)
			}

			actualBinary, err := os.ReadFile(observedBinary)
			require.NoError(t, err)
			require.Equal(t, binary, actualBinary)
			definition, err := os.ReadFile(definitionPath)
			require.NoError(t, err)
			require.Equal(t, string(originalDefinition), string(definition), "temporary files must not overwrite the package definition")
			if tt.apiVersion == v1alpha1.APIVersion {
				stagedBinary, err := os.ReadFile(filepath.Join(pkgLayout.DirPath(), "zarf-injector"))
				require.NoError(t, err, "legacy temporary files must remain in the package layout after deployment")
				require.Equal(t, binary, stagedBinary)
			} else {
				injectorPath, err := os.Readlink(injectorLink)
				require.NoError(t, err)
				require.NoDirExists(t, filepath.Dir(injectorPath), "temporary files must be cleaned up after deployment")
			}
			text, err := os.ReadFile(filepath.Join(output, "text"))
			require.NoError(t, err)
			require.Equal(t, tt.expectedText, string(text))
			if tt.apiVersion == v1beta1.APIVersion {
				literal, err := os.ReadFile(filepath.Join(output, "###ZARF_TEMP###", "literal"))
				require.NoError(t, err)
				require.Equal(t, tt.expectedText, string(literal))
			}
		})
	}
}

func TestDeployLegacyBuiltinsByAPIVersion(t *testing.T) {
	t.Parallel()
	for _, apiVersion := range []string{v1alpha1.APIVersion, v1beta1.APIVersion} {
		t.Run(apiVersion, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "text"), []byte("###ZARF_GIT_AUTH_PUSH###\n{{ .State.Git.PushUsername }}"), 0o600))
			output := filepath.Join(t.TempDir(), "result")
			pkg := api.Package{
				APIVersion: apiVersion,
				Kind:       api.ZarfPackageConfig,
				Metadata:   api.PackageMetadata{Name: "builtin-templates"},
				Components: []api.Component{{Name: "files", Files: []api.File{{Source: "text", Destination: output, EnableTemplating: true}}}},
			}
			pkgLayout, err := assemble.AssemblePackage(ctx, &load.ResolvedPackage{Definition: pkg, Resources: load.NewResourceSet(dir)}, assemble.AssembleOptions{SkipSBOM: true})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
			d := deployer{
				s:  &state.State{GitServer: state.GitServerInfo{PushUsername: "git-user", PushPassword: "secret-password"}},
				vc: ptmpl.GetZarfVariableConfig(ctx, false),
			}
			_, err = d.deployComponents(ctx, pkgLayout, DeployOptions{})
			require.NoError(t, err)
			contents, err := os.ReadFile(output)
			require.NoError(t, err)
			if apiVersion == v1alpha1.APIVersion {
				require.Equal(t, "secret-password\ngit-user\n", string(contents))
			} else {
				require.Equal(t, "###ZARF_GIT_AUTH_PUSH###\ngit-user", string(contents))
			}
		})
	}
}
