// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/opencontainers/go-digest"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/config/lang"
	internalv1alpha1 "github.com/zarf-dev/zarf/src/internal/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/internal/checksum"
	"github.com/zarf-dev/zarf/src/internal/healthchecks"
	"github.com/zarf-dev/zarf/src/internal/packager/helm"
	"github.com/zarf-dev/zarf/src/internal/packager/requirements"
	ptmpl "github.com/zarf-dev/zarf/src/internal/packager/template"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/feature"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/packager/actions"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/template"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/pkg/variables"
	"github.com/zarf-dev/zarf/src/types"
	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// DeployOptions are optional parameters to Deploy. Component selection is applied
// by filtering the package before deployment.
type DeployOptions struct {
	// SetVariables supplies deploy-time variable overrides.
	SetVariables map[string]string
	// Values supplies deploy-time package value overrides.
	Values value.Values
	// NamespaceOverride overrides the namespace used by deployed resources.
	NamespaceOverride string
	// ValuesOverridesMap supplies per-component chart value overrides.
	ValuesOverridesMap ValuesOverrides
	// Connectivity controls whether deployment uses connected or air-gap mode.
	Connectivity state.PackageConnectivity
	// TakeOwnership adopts any pre-existing K8s resources into the Helm charts managed by Zarf
	TakeOwnership bool
	// Force Helm to take ownership of conflicting fields during Server-Side Apply operations
	ForceConflicts bool
	// Timeout for Helm operations
	Timeout time.Duration
	// Retries is the maximum attempts for retryable deployment operations, including transient Helm admission-webhook failures.
	Retries int
	// Number of layers to push concurrently per image
	OCIConcurrency int
	// BlobUploadChunkSize sets the target chunk size in bytes for image blob uploads.
	// Zero disables chunking.
	BlobUploadChunkSize int64
	// Remote Options for image pushes
	types.RemoteOptions
	// How to configure Zarf state if it's not already been configured
	GitServer    state.GitServerInfo
	RegistryInfo state.RegistryInfo
	InjectorPort int
	// InjectorImage is the injector container image. Proxy mode defaults to the image saved in cluster state and requires an image on first init.
	InjectorImage string
	// InjectorNodeSelector defines labels that candidate nodes must match for injector pod scheduling.
	InjectorNodeSelector map[string]string
	// InjectorTolerations are the tolerations applied to the injector pod to allow scheduling on tainted nodes.
	InjectorTolerations []corev1.Toleration
	// InjectorPodTemplate is an optional declarative Pod manifest used to mutate the injector pod.
	InjectorPodTemplate *corev1.Pod
	// InjectorServiceTemplate is an optional declarative Service manifest used to mutate the injector service.
	InjectorServiceTemplate *corev1.Service
	// AgentTLS allows providing user-managed TLS certificates for the agent. When nil, certs are auto-generated.
	AgentTLS *pki.GeneratedPKI
	// AgentMutationPolicy controls whether the agent mutates by default (default-mutate) or only on explicit label (default-ignore).
	AgentMutationPolicy state.MutationPolicy
	// Source identifies the resolved package source for event provenance.
	Source string
	// IsInteractive decides if Zarf can interactively prompt users through the CLI
	IsInteractive bool
	// SkipValuesSchemaValidation skips validation of the merged package values against the package schema.
	SkipValuesSchemaValidation bool
	// SkipArchitectureCheck allows application images to deploy to nodes with a different architecture.
	// The operator must configure emulation on the target nodes.
	SkipArchitectureCheck bool
	// SkipVersionCheck skips version requirement validation
	SkipVersionCheck bool
}

// Validate checks whether the deployment options are supported by the package.
func (opts DeployOptions) Validate(pkg api.Package) error {
	if err := oci.ValidateBlobUploadChunkSize(opts.BlobUploadChunkSize); err != nil {
		return err
	}
	if !opts.Connectivity.IsValid() {
		return fmt.Errorf("unsupported package connectivity mode %q", opts.Connectivity)
	}
	if pkg.GetAPIVersion() == v1beta1.APIVersion && len(opts.SetVariables) > 0 {
		return fmt.Errorf("variables are not supported in v1beta1 packages; use package values instead")
	}
	if opts.Connectivity.IsConnected() && pkg.IsInitConfig() {
		return fmt.Errorf("connected mode is not supported for init packages")
	}
	if opts.SkipArchitectureCheck && pkg.IsInitConfig() {
		return fmt.Errorf("skipping architecture checks is not supported for init packages")
	}
	return nil
}

func (opts DeployOptions) deployConfig(pkg api.Package) state.DeployConfig {
	selectors, _ := pkg.ComponentSelectors()
	return state.DeployConfig{
		SetVariables:       opts.SetVariables,
		Values:             opts.Values,
		NamespaceOverride:  opts.NamespaceOverride,
		ValuesOverridesMap: opts.ValuesOverridesMap,
		ComponentSelectors: selectors,
		Connectivity:       opts.Connectivity,
	}
}

// deployer tracks mutable fields across deployments. Because components can create a cluster and create state
// any of these fields are subject to change from one component to the next
type deployer struct {
	s            *state.State
	c            *cluster.Cluster
	vc           *variables.VariableConfig
	vals         value.Values
	deployedPkg  *state.DeployedPackage
	deployConfig state.DeployConfig
	configDigest digest.Digest

	// runtimeDir holds runtime files across components. v1alpha1 uses the package layout.
	runtimeDir string
}

// DeployResult is the result of a successful deploy
type DeployResult struct {
	DeployedComponents []state.DeployedComponent
	VariableConfig     *variables.VariableConfig
	Values             value.Values
}

// Deploy deploys the components present in pkgLayout and returns their deployment
// records, variable configuration, and values on success.
// Component selection and its provenance come from the already-filtered layout.
func Deploy(ctx context.Context, pkgLayout *layout.PackageLayout, opts DeployOptions) (DeployResult, error) {
	start := time.Now()
	pkg := pkgLayout.Definition()
	internalv1alpha1.WarnIfDeprecated(ctx, pkg)
	if err := opts.Validate(pkg); err != nil {
		return DeployResult{}, err
	}
	if err := validatePackageSecretSize(pkg, pkgLayout.Digest(), opts.deployConfig(pkg)); err != nil {
		return DeployResult{}, err
	}

	// Validate operational requirements before proceeding
	if !opts.SkipVersionCheck {
		if err := requirements.ValidateVersionRequirements(pkg.Build.VersionRequirements); err != nil {
			return DeployResult{}, fmt.Errorf("%w If you cannot upgrade Zarf you may skip this check with --skip-version-check. Unexpected behavior or errors may occur", err)
		}
	}

	if !feature.IsEnabled(feature.RegistryProxy) && opts.RegistryInfo.RegistryMode == state.RegistryModeProxy {
		return DeployResult{}, fmt.Errorf("the registry proxy feature gate is not enabled")
	}

	l := logger.From(ctx)
	l.Info("starting deploy", "package", pkg.Metadata.Name)

	if opts.InjectorPort == 0 && opts.RegistryInfo.RegistryMode == state.RegistryModeProxy {
		opts.InjectorPort = state.ZarfInjectorDefaultHostPort
	}

	if pkg.Metadata.YOLO {
		opts.Connectivity = state.PackageConnectivityConnected
	}

	if opts.NamespaceOverride != "" {
		if err := pkgLayout.OverrideNamespace(opts.NamespaceOverride); err != nil {
			return DeployResult{}, err
		}
		pkg = pkgLayout.Definition()
	}

	if opts.Retries == 0 {
		opts.Retries = config.ZarfDefaultRetries
	}
	if opts.Timeout == 0 {
		opts.Timeout = config.ZarfDefaultTimeout
	}

	if err := pkgLayout.Filter(filters.ByLocalOS(runtime.GOOS)); err != nil {
		return DeployResult{}, err
	}
	if opts.Connectivity.IsConnected() {
		pkgLayout.RemoveImages()
		pkgLayout.RemoveRepositories()
	}
	pkg = pkgLayout.Definition()

	variableConfig, err := getPopulatedVariableConfig(ctx, pkg, opts.SetVariables, opts.IsInteractive)
	if err != nil {
		return DeployResult{}, err
	}

	vals, err := loadDeploymentValues(ctx, pkgLayout, opts.Values, opts.SkipValuesSchemaValidation)
	if err != nil {
		return DeployResult{}, err
	}

	d := deployer{
		vc:   variableConfig,
		vals: vals,
	}

	l.Debug("variables populated", "time", time.Since(start))

	// Fail before deploying anything if a templated action, manifest, file, or chart value mapping references a value without a key
	if err := validateTemplateRefs(ctx, pkgLayout, vals); err != nil {
		return DeployResult{}, fmt.Errorf("package references values that cannot be resolved (value templates must be explicitly defined, even if empty): %w", err)
	}

	deployedComponents, err := d.deployComponents(ctx, pkgLayout, opts)
	if err != nil {
		return DeployResult{}, err
	}
	if len(deployedComponents) == 0 {
		l.Warn("no components were selected for deployment. Inspect the package to view the available components and select components interactively or by name with \"--components\"")
	}
	l.Debug("deployment complete", "duration", time.Since(start))

	// assemble the result
	deployResult := DeployResult{
		DeployedComponents: deployedComponents,
		VariableConfig:     d.vc,
		Values:             d.vals,
	}
	return deployResult, nil
}

// loadDeploymentValues loads a package's assembled values, applies deploy-time overrides, and validates the result.
func loadDeploymentValues(ctx context.Context, pkgLayout *layout.PackageLayout, overrides value.Values, skipSchemaValidation bool) (value.Values, error) {
	pkg := pkgLayout.Definition()
	if !feature.IsEnabled(feature.Values) && (len(pkg.Values.Files) > 0 || len(overrides) > 0) {
		return nil, fmt.Errorf("package-level values passed in but \"%s\" feature is not enabled."+
			" Run again with --features=\"%s=true\"", feature.Values, feature.Values)
	}

	valuesPath := filepath.Join(pkgLayout.DirPath(), layout.ValuesYAML)
	vals, err := value.ParseLocalFile(ctx, valuesPath)
	if err != nil {
		return nil, err
	}
	vals.DeepMerge(overrides)

	if pkgLayout.HasValuesSchema() && !skipSchemaValidation {
		schemaPath := filepath.Join(pkgLayout.DirPath(), layout.ValuesSchema)
		if err := vals.Validate(ctx, schemaPath, value.ValidateOptions{}); err != nil {
			return nil, fmt.Errorf("values validation failed: %w", err)
		}
		logger.From(ctx).Debug("values validated against schema", "schemaPath", schemaPath)
	}

	return vals, nil
}

func (d *deployer) isConnectedToCluster() bool {
	return d.c != nil
}

func (d *deployer) startDeploymentState(ctx context.Context, pkgLayout *layout.PackageLayout, opts DeployOptions) error {
	if d.deployedPkg != nil {
		return nil
	}

	pkg := pkgLayout.Definition()
	deployedPkg, err := d.c.GetDeployedPackage(ctx, pkg.Metadata.Name, state.WithPackageNamespaceOverride(opts.NamespaceOverride))
	switch {
	case err == nil:
		deployedPkg.Generation++
	case kerrors.IsNotFound(err):
		deployedPkg, err = state.NewDeployedPackage(
			pkg,
			pkgLayout.Digest(),
			config.CLIVersion,
			nil,
			1,
			state.WithPackageNamespaceOverride(opts.NamespaceOverride),
		)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("load deployed package state: %w", err)
	}

	if err := deployedPkg.SetPackageDefinition(pkg); err != nil {
		return err
	}
	deployedPkg.Digest = pkgLayout.Digest()
	deployedPkg.CLIVersion = config.CLIVersion
	deployedPkg.NamespaceOverride = opts.NamespaceOverride

	d.deployConfig = opts.deployConfig(pkg)
	d.configDigest, err = d.deployConfig.Digest()
	if err != nil {
		return fmt.Errorf("digest deploy config: %w", err)
	}
	deployedPkg.AppendEvent(d.deployPackageEvent(pkgLayout, opts, state.EventOutcomeInProgress))
	d.deployedPkg = deployedPkg
	return d.c.StoreDeployedPackage(ctx, *d.deployedPkg)
}

func (d *deployer) prepareDeploymentState(ctx context.Context, pkgLayout *layout.PackageLayout, opts DeployOptions) error {
	if d.s == nil {
		var err error
		d.s, err = setupState(ctx, d.c, opts.Connectivity.IsConnected())
		if err != nil {
			return fmt.Errorf("setup Zarf state: %w", err)
		}
	}
	if opts.Connectivity.IsConnected() && opts.RegistryInfo.Address != "" {
		d.s.RegistryInfo.Address = opts.RegistryInfo.Address
	}
	if err := d.startDeploymentState(ctx, pkgLayout, opts); err != nil {
		return fmt.Errorf("start package deployment state: %w", err)
	}
	return nil
}

func (d *deployer) deployPackageEvent(pkgLayout *layout.PackageLayout, opts DeployOptions, outcome state.EventOutcome) state.PackageEvent {
	pkg := pkgLayout.Definition()
	return state.PackageEvent{
		Type:         state.EventTypeDeploy,
		Outcome:      outcome,
		Timestamp:    time.Now(),
		Version:      pkg.Metadata.Version,
		Flavor:       pkg.Build.Flavor,
		Digest:       digest.Digest(pkgLayout.Digest()),
		Source:       opts.Source,
		ConfigDigest: d.configDigest,
	}
}

func (d *deployer) persistDeploymentState(ctx context.Context, components []state.DeployedComponent) error {
	if d.deployedPkg == nil {
		return nil
	}
	d.deployedPkg.SetDeployedComponents(components)
	return d.c.StoreDeployedPackage(ctx, *d.deployedPkg)
}

func (d *deployer) deployComponents(ctx context.Context, pkgLayout *layout.PackageLayout, opts DeployOptions) (deployedComponents []state.DeployedComponent, err error) {
	l := logger.From(ctx)
	pkg := pkgLayout.Definition()
	deployedComponents = []state.DeployedComponent{}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("failed to get working directory: %w", err)
	}

	d.runtimeDir = pkgLayout.DirPath()
	if pkg.GetAPIVersion() != v1alpha1.APIVersion {
		d.runtimeDir, err = utils.MakeTempDir(config.CommonOptions.TempDirectory)
		if err != nil {
			return nil, err
		}
		defer func() {
			err = errors.Join(err, os.RemoveAll(d.runtimeDir))
		}()
	}

	for _, component := range pkg.Components {
		if component.RequiresCluster() && !d.isConnectedToCluster() {
			timeout := cluster.DefaultTimeout
			if pkg.IsInitConfig() {
				timeout = 5 * time.Minute
			}
			connectCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			d.c, err = cluster.NewWithWait(connectCtx)
			if err != nil {
				return nil, fmt.Errorf("unable to connect to the Kubernetes cluster: %w", err)
			}
			if err := d.verifyPackageIsDeployable(ctx, pkgLayout, opts.SkipArchitectureCheck); err != nil {
				return nil, fmt.Errorf("package is not deployable to this system: %w", err)
			}
		}
		if component.RequiresCluster() && !pkg.IsInitConfig() && (d.s == nil || d.deployedPkg == nil) {
			if err := d.prepareDeploymentState(ctx, pkgLayout, opts); err != nil {
				return nil, err
			}
		}

		packageGeneration := 1
		if d.deployedPkg != nil {
			packageGeneration = d.deployedPkg.Generation
		}
		deployedComponent := state.DeployedComponent{
			Name:               component.Name,
			Status:             state.ComponentStatusDeploying, //nolint:staticcheck // Legacy status remains persisted for compatibility.
			LastEvent:          state.ComponentEvent{Type: state.EventTypeDeploy, Outcome: state.EventOutcomeInProgress, Timestamp: time.Now()},
			ObservedGeneration: packageGeneration,
		}

		// Ensure we don't overwrite any installedCharts data when updating the package secret.
		if d.isConnectedToCluster() {
			installedCharts, err := d.c.GetInstalledChartsForComponent(ctx, pkg.Metadata.Name, component, state.WithPackageNamespaceOverride(opts.NamespaceOverride))
			if err != nil {
				l.Debug("unable to fetch installed Helm charts", "component", component.Name, "error", err.Error())
			}
			deployedComponent.InstalledCharts = installedCharts
		}

		deployedComponents = append(deployedComponents, deployedComponent)
		idx := len(deployedComponents) - 1

		var charts []state.InstalledChart
		var deployErr error
		// InitState creates the Zarf namespace required to persist deployed package state.
		if pkg.IsInitConfig() && component.RequiresCluster() && d.s == nil {
			if err := d.initState(ctx, pkg, opts); err != nil {
				return nil, err
			}
		}
		if pkg.IsInitConfig() && d.isConnectedToCluster() && d.deployedPkg == nil && d.s != nil {
			if err := d.startDeploymentState(ctx, pkgLayout, opts); err != nil {
				return nil, fmt.Errorf("start package deployment state: %w", err)
			}
		}
		if err := d.persistDeploymentState(ctx, deployedComponents); err != nil {
			return nil, err
		}
		if pkg.IsInitConfig() {
			charts, deployErr = d.deployInitComponent(ctx, pkgLayout, component, opts)
		} else {
			charts, deployErr = d.deployComponent(ctx, pkgLayout, component, false, false, opts)
		}

		onDeploy := component.Actions.OnDeploy
		onSuccess := func() error {
			if err := actions.Run(ctx, cwd, onDeploy.OnSuccess, actions.RunOptions{
				DefaultConfig:  onDeploy.Defaults,
				VariableConfig: d.vc,
				Values:         d.vals,
				StateAccess:    template.StateAccess{State: d.s, AccessKeys: component.StateAccess},
			}); err != nil {
				return fmt.Errorf("unable to run component success action: %w", err)
			}
			return nil
		}
		if deployErr == nil && pkg.GetAPIVersion() != v1alpha1.APIVersion {
			deployErr = onSuccess()
		}

		onFailure := func() {
			if err := actions.Run(ctx, cwd, onDeploy.OnFailure, actions.RunOptions{
				DefaultConfig:  onDeploy.Defaults,
				VariableConfig: d.vc,
				Values:         d.vals,
				StateAccess:    template.StateAccess{State: d.s, AccessKeys: component.StateAccess},
			}); err != nil {
				l.Debug("unable to run component failure action", "error", err.Error())
			}
		}

		if deployErr != nil {
			cleanup := func(ctx context.Context) error {
				onFailure()
				l.Debug("component deployment failed", "component", component.Name, "error", deployErr.Error())
				deployedComponents[idx].Status = state.ComponentStatusFailed //nolint:staticcheck // Legacy status remains persisted for compatibility.
				deployedComponents[idx].LastEvent = state.ComponentEvent{Type: state.EventTypeDeploy, Outcome: state.EventOutcomeFailed, Timestamp: time.Now()}
				deployedComponents[idx].InstalledCharts = state.MergeInstalledChartsForComponent(deployedComponents[idx].InstalledCharts, charts, true)
				if d.deployedPkg != nil {
					d.deployedPkg.AppendEvent(d.deployPackageEvent(pkgLayout, opts, state.EventOutcomeFailed))
				}
				return d.persistDeploymentState(ctx, deployedComponents)
			}
			select {
			case <-ctx.Done():
				// Use background context here in order to ensure the cleanup logic can run when the context is cancelled.
				return nil, fmt.Errorf("context cancelled while deploying component %q: %w", component.Name, errors.Join(deployErr, cleanup(context.Background())))
			default:
				return nil, fmt.Errorf("unable to deploy component %q: %w", component.Name, errors.Join(deployErr, cleanup(ctx)))
			}
		}

		// Update the package secret to indicate that we successfully deployed this component.
		deployedComponents[idx].InstalledCharts = state.MergeInstalledChartsForComponent(deployedComponents[idx].InstalledCharts, charts, false)
		deployedComponents[idx].Status = state.ComponentStatusSucceeded //nolint:staticcheck // Legacy status remains persisted for compatibility.
		deployedComponents[idx].LastEvent = state.ComponentEvent{Type: state.EventTypeDeploy, Outcome: state.EventOutcomeSucceeded, Timestamp: time.Now()}
		if err := d.persistDeploymentState(ctx, deployedComponents); err != nil {
			return nil, err
		}

		// Alpha success hooks observe the saved successful deployment.
		if pkg.GetAPIVersion() == v1alpha1.APIVersion {
			if err := onSuccess(); err != nil {
				onFailure()
				if d.deployedPkg != nil {
					d.deployedPkg.AppendEvent(d.deployPackageEvent(pkgLayout, opts, state.EventOutcomeFailed))
				}
				return nil, errors.Join(err, d.persistDeploymentState(ctx, deployedComponents))
			}
		}
	}

	if d.deployedPkg != nil {
		d.deployedPkg.AppendEvent(d.deployPackageEvent(pkgLayout, opts, state.EventOutcomeSucceeded))
		d.deployedPkg.SetDeployConfig(d.deployConfig)
		if err := d.persistDeploymentState(ctx, deployedComponents); err != nil {
			return nil, err
		}
	}
	return deployedComponents, nil
}

// internalServicesFor returns the state services Zarf will deploy internally in this init run.
func internalServicesFor(components []api.Component, opts DeployOptions) state.ServiceSet {
	services := state.NewServiceSet()
	registryExternal := opts.RegistryInfo.Address != ""
	for _, c := range components {
		switch c.Service.Name {
		case api.ServiceGitServer:
			services.Add(state.GitKey)
		case api.ServiceRegistry, api.ServiceSeedRegistry, api.ServiceInjector:
			if !registryExternal {
				services.Add(state.RegistryKey)
			}
		case api.ServiceAgent:
			services.Add(state.AgentKey)
		}
	}
	return services
}

func (d *deployer) initState(ctx context.Context, pkg api.Package, opts DeployOptions) error {
	// TODO: Let host-managed init components declare appliance cleanup ownership without relying on the "k3s" name.
	applianceMode := false
	for _, component := range pkg.Components {
		if component.Name == "k3s" {
			applianceMode = true
			break
		}
	}

	var err error
	d.s, err = d.c.InitState(ctx, cluster.InitStateOptions{
		ApplianceMode:       applianceMode,
		GitServer:           opts.GitServer,
		RegistryInfo:        opts.RegistryInfo,
		InjectorPort:        opts.InjectorPort,
		AgentTLS:            opts.AgentTLS,
		AgentMutationPolicy: opts.AgentMutationPolicy,
		InternalServices:    internalServicesFor(pkg.Components, opts),
	})
	if err != nil {
		return fmt.Errorf("unable to initialize Zarf state: %w", err)
	}
	return nil
}

func (d *deployer) deployInitComponent(ctx context.Context, pkgLayout *layout.PackageLayout, component api.Component, opts DeployOptions) ([]state.InstalledChart, error) {
	l := logger.From(ctx)
	pkg := pkgLayout.Definition()
	isSeedRegistry := component.Service.Name == api.ServiceSeedRegistry
	isRegistry := component.Service.Name == api.ServiceRegistry
	isInjector := component.Service.Name == api.ServiceInjector
	isAgent := component.Service.Name == api.ServiceAgent

	if d.s != nil {
		if !d.s.RegistryInfo.IsInternal() && (isSeedRegistry || isInjector || isRegistry) {
			l.Info("skipping init package component since external registry information was provided", "component", component.Name)
			return nil, nil
		}
	}

	// Before deploying the seed registry, start the injector
	if isSeedRegistry {
		switch d.s.RegistryInfo.RegistryMode {
		case state.RegistryModeProxy:
			if opts.InjectorImage != "" {
				d.s.InjectorInfo.Image = opts.InjectorImage
			}
			if d.s.InjectorInfo.Image == "" {
				return nil, fmt.Errorf("injector image is required for proxy registry mode when no previous proxy injector image is saved in cluster state; provide --injector-image")
			}

			payloadCMs, shasum, err := d.c.CreateInjectorConfigMaps(ctx, d.runtimeDir, pkgLayout.GetImageDirPath(), component.GetImages(), pkg.Metadata.Name)
			if err != nil {
				return nil, err
			}
			d.s.InjectorInfo.PayLoadConfigMapAmount = len(payloadCMs)
			d.s.InjectorInfo.PayLoadShaSum = shasum
		case state.RegistryModeNodePort:
			injectorOpts, err := d.resolveInjectorOptions(opts)
			if err != nil {
				return nil, err
			}
			seedImage, seedPort, err := d.c.StartInjection(ctx, d.runtimeDir, pkgLayout.GetImageDirPath(), component.GetImages(), pkg.Metadata.Name, pkg.Metadata.Architecture, injectorOpts)
			if err != nil {
				return nil, err
			}
			d.s.InjectorInfo.Image = seedImage
			d.s.InjectorInfo.Port = seedPort
		}
		// Save the injector updates to state
		if err := d.c.SaveState(ctx, d.s); err != nil {
			return nil, err
		}

		switch d.s.RegistryInfo.RegistryMode {
		case state.RegistryModeNodePort, state.RegistryModeProxy:
			logBootstrapRuntimeDiagnostics(ctx, d.c, state.LocalhostRegistryAddress(d.s.IPFamily, d.s.InjectorInfo.Port))
		}
	}

	// Skip image checksum if component is agent.
	// Skip image push if component is seed registry.
	charts, err := d.deployComponent(ctx, pkgLayout, component, isAgent, isSeedRegistry, opts)
	if err != nil {
		return nil, err
	}
	if isRegistry && d.s.RegistryInfo.IsInternal() {
		if err := d.c.UpdateZarfManagedImageSecrets(ctx, d.s); err != nil {
			return nil, fmt.Errorf("unable to reconcile Zarf-managed image pull secrets: %w", err)
		}
	}

	// Do cleanup for when we inject the seed registry during initialization
	if isSeedRegistry && d.s.RegistryInfo.RegistryMode == state.RegistryModeNodePort {
		if err := d.c.StopInjection(ctx); err != nil {
			return nil, fmt.Errorf("failed to delete injector resources: %w", err)
		}
	}

	return charts, nil
}

func (d *deployer) resolveInjectorOptions(opts DeployOptions) (cluster.ZarfInjectorOptions, error) {
	injectorOpts := cluster.ZarfInjectorOptions{
		Image:           opts.InjectorImage,
		NodeSelector:    opts.InjectorNodeSelector,
		Tolerations:     append([]corev1.Toleration(nil), opts.InjectorTolerations...),
		PodTemplate:     opts.InjectorPodTemplate,
		ServiceTemplate: opts.InjectorServiceTemplate,
	}
	if d.s != nil {
		injectorOpts.InjectorNodePort = uint16(d.s.InjectorInfo.Port)
		injectorOpts.RegistryNodePort = uint16(d.s.RegistryInfo.Port)
		injectorOpts.IPFamily = d.s.IPFamily
	}

	if len(d.vals) > 0 {
		if rawNodeSelector, err := d.vals.Extract(value.Path(".injector.nodeSelector")); err == nil && rawNodeSelector != nil {
			data, err := yaml.Marshal(rawNodeSelector)
			if err != nil {
				return injectorOpts, fmt.Errorf("unable to encode .injector.nodeSelector values: %w", err)
			}
			var ns map[string]string
			if err := yaml.Unmarshal(data, &ns); err != nil {
				return injectorOpts, fmt.Errorf("unable to decode .injector.nodeSelector values: %w", err)
			}
			if injectorOpts.NodeSelector == nil {
				injectorOpts.NodeSelector = map[string]string{}
			}
			for k, v := range ns {
				if _, exists := injectorOpts.NodeSelector[k]; !exists {
					injectorOpts.NodeSelector[k] = v
				}
			}
		}

		if rawTolerations, err := d.vals.Extract(value.Path(".injector.tolerations")); err == nil && rawTolerations != nil {
			data, err := yaml.Marshal(rawTolerations)
			if err != nil {
				return injectorOpts, fmt.Errorf("unable to encode .injector.tolerations values: %w", err)
			}
			var tols []corev1.Toleration
			if err := yaml.Unmarshal(data, &tols); err != nil {
				return injectorOpts, fmt.Errorf("unable to decode .injector.tolerations values: %w", err)
			}
			injectorOpts.Tolerations = append(injectorOpts.Tolerations, tols...)
		}

		if rawPodTemplate, err := d.vals.Extract(value.Path(".injector.podTemplate")); err == nil && rawPodTemplate != nil {
			if injectorOpts.PodTemplate == nil {
				data, err := yaml.Marshal(rawPodTemplate)
				if err != nil {
					return injectorOpts, fmt.Errorf("unable to encode .injector.podTemplate values: %w", err)
				}
				pod := &corev1.Pod{}
				if err := yaml.Unmarshal(data, pod); err != nil {
					return injectorOpts, fmt.Errorf("unable to decode .injector.podTemplate values: %w", err)
				}
				injectorOpts.PodTemplate = pod
			}
		}

		if rawSvcTemplate, err := d.vals.Extract(value.Path(".injector.serviceTemplate")); err == nil && rawSvcTemplate != nil {
			if injectorOpts.ServiceTemplate == nil {
				data, err := yaml.Marshal(rawSvcTemplate)
				if err != nil {
					return injectorOpts, fmt.Errorf("unable to encode .injector.serviceTemplate values: %w", err)
				}
				svc := &corev1.Service{}
				if err := yaml.Unmarshal(data, svc); err != nil {
					return injectorOpts, fmt.Errorf("unable to decode .injector.serviceTemplate values: %w", err)
				}
				injectorOpts.ServiceTemplate = svc
			}
		}
	}

	return injectorOpts, nil
}

func (d *deployer) deployComponent(ctx context.Context, pkgLayout *layout.PackageLayout, component api.Component, noImgChecksum bool, noImgPush bool, opts DeployOptions) (_ []state.InstalledChart, err error) {
	l := logger.From(ctx)
	start := time.Now()

	l.Info("deploying component", "name", component.Name)

	hasImages := len(component.GetImages()) > 0 && !noImgPush
	hasCharts := len(component.Charts) > 0
	hasManifests := len(component.Manifests) > 0
	hasRepos := len(component.Repositories) > 0
	hasFiles := len(component.Files) > 0

	onDeploy := component.Actions.OnDeploy
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("failed to get working directory: %w", err)
	}

	if component.RequiresCluster() {
		// Setup the state in the config
		if d.s == nil {
			var err error
			d.s, err = setupState(ctx, d.c, opts.Connectivity.IsConnected())
			if err != nil {
				return nil, err
			}
		}
	}

	applicationTemplates, err := ptmpl.GetZarfTemplates(ctx, pkgLayout.Definition().GetAPIVersion(), component.Service.Name, d.s)
	if err != nil {
		return nil, err
	}
	d.vc.SetApplicationTemplates(applicationTemplates)

	// Populate objects available to templates in before actions
	if err := actions.Run(ctx, cwd, onDeploy.Before, actions.RunOptions{
		DefaultConfig:  onDeploy.Defaults,
		VariableConfig: d.vc,
		Values:         d.vals,
		StateAccess:    template.StateAccess{State: d.s, AccessKeys: component.StateAccess},
	}); err != nil {
		return nil, fmt.Errorf("unable to run component before action: %w", err)
	}

	if hasFiles {
		if err := d.processComponentFiles(ctx, pkgLayout, component); err != nil {
			return nil, fmt.Errorf("unable to process the component files: %w", err)
		}
	}

	if hasImages {
		refs := []transform.Image{}
		for _, img := range component.GetImages() {
			ref, err := transform.ParseImageRef(img)
			if err != nil {
				return nil, fmt.Errorf("failed to create ref for image %s: %w", img, err)
			}
			refs = append(refs, ref)
		}
		pushOpts := images.PushOptions{
			OCIConcurrency:        opts.OCIConcurrency,
			BlobUploadChunkSize:   opts.BlobUploadChunkSize,
			PlainHTTP:             opts.PlainHTTP,
			NoChecksum:            noImgChecksum,
			Retries:               opts.Retries,
			InsecureSkipTLSVerify: opts.InsecureSkipTLSVerify,
			Cluster:               d.c,
		}
		err := images.Push(ctx, refs, pkgLayout.GetImageDirPath(), d.s.RegistryInfo, pushOpts)
		if err != nil {
			return nil, fmt.Errorf("unable to push images to the registry: %w", err)
		}
	}

	if hasRepos {
		if err := pushComponentReposToRegistry(ctx, component, pkgLayout, d.s.GitServer, d.c, opts.Retries); err != nil {
			return nil, fmt.Errorf("unable to push the repos to the repository: %w", err)
		}
	}

	g, gCtx := errgroup.WithContext(ctx)
	for idx, data := range component.DataInjections {
		tmpDir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
		if err != nil {
			return nil, err
		}
		defer func() {
			err = errors.Join(err, os.RemoveAll(tmpDir))
		}()
		dataInjectionsPath, err := pkgLayout.GetComponentDir(ctx, tmpDir, component.Name, layout.DataComponentDir)
		if err != nil {
			return nil, err
		}
		g.Go(func() error {
			return d.c.HandleDataInjection(gCtx, data, dataInjectionsPath, idx)
		})
	}

	charts := []state.InstalledChart{}
	if hasCharts {
		helmCharts, err := d.installCharts(ctx, pkgLayout, component, opts)
		charts = append(charts, helmCharts...)
		if err != nil {
			return charts, err
		}
	}

	if hasManifests {
		chartsFromManifests, err := d.installManifests(ctx, pkgLayout, component, opts)
		charts = append(charts, chartsFromManifests...)
		if err != nil {
			return charts, err
		}
	}

	// Populate objects available to templates in after actions
	if err := actions.Run(ctx, cwd, onDeploy.After, actions.RunOptions{
		DefaultConfig:  onDeploy.Defaults,
		VariableConfig: d.vc,
		Values:         d.vals,
		StateAccess:    template.StateAccess{State: d.s, AccessKeys: component.StateAccess},
	}); err != nil {
		return charts, fmt.Errorf("unable to run component after action: %w", err)
	}

	if len(component.HealthChecks) > 0 {
		healthCheckContext, cancel := context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
		l.Info("running health checks")
		if err := healthchecks.Run(healthCheckContext, d.c.Watcher, component.HealthChecks); err != nil {
			return charts, fmt.Errorf("health checks failed: %w", err)
		}
	}

	if err := g.Wait(); err != nil {
		return charts, err
	}
	l.Debug("done deploying component", "name", component.Name, "duration", time.Since(start))
	return charts, nil
}

func (d *deployer) installCharts(ctx context.Context, pkgLayout *layout.PackageLayout, component api.Component, opts DeployOptions) (_ []state.InstalledChart, err error) {
	l := logger.From(ctx)
	pkg := pkgLayout.Definition()
	installedCharts := []state.InstalledChart{}

	tmpDir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(tmpDir))
	}()

	chartDir, err := pkgLayout.GetComponentDir(ctx, tmpDir, component.Name, layout.ChartsComponentDir)
	if err != nil {
		return nil, err
	}
	valuesDir, err := pkgLayout.GetComponentDir(ctx, tmpDir, component.Name, layout.ValuesComponentDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to get values: %w", err)
	}

	for _, chart := range component.Charts {
		// Do not wait for the chart to be ready if data injections are present.
		if len(component.DataInjections) > 0 {
			chart.SkipWait = true
		}

		if err := templateValuesFiles(ctx, chart, valuesDir, templateValuesFilesOpts{
			variableConfig: d.vc,
			pkg:            pkg,
			vals:           d.vals,
			s:              d.s,
			stateAccess:    component.StateAccess,
		}); err != nil {
			return installedCharts, err
		}

		valuesOverrides, err := generateValuesOverrides(ctx, chart, component.Name, overrideOpts{
			variableConfig:     d.vc,
			values:             d.vals,
			valuesOverridesMap: opts.ValuesOverridesMap,
		})
		if err != nil {
			return installedCharts, err
		}

		helmOpts := helm.InstallUpgradeOptions{
			TakeOwnership:     opts.TakeOwnership,
			ForceConflicts:    opts.ForceConflicts,
			VariableConfig:    d.vc,
			State:             d.s,
			Cluster:           d.c,
			ConnectedDeploy:   opts.Connectivity.IsConnected(),
			Timeout:           opts.Timeout,
			Retries:           opts.Retries,
			PkgName:           pkg.Metadata.Name,
			NamespaceOverride: opts.NamespaceOverride,
			IsInteractive:     opts.IsInteractive,
		}
		helmChart, values, err := helm.LoadChartData(chart, layout.ChartPaths{ChartsDir: chartDir, ValuesDir: valuesDir}, valuesOverrides)
		if err != nil {
			return installedCharts, fmt.Errorf("failed to load chart data: %w", err)
		}
		l.Debug("loaded chart", "metadata", helmChart.Metadata)

		connectStrings, installedChartName, err := helm.InstallOrUpgradeChart(ctx, chart, helmChart, values, helmOpts)
		if err != nil {
			installedCharts = append(installedCharts, state.InstalledChart{Namespace: chart.Namespace, ChartName: installedChartName, ConnectStrings: connectStrings, Status: state.ChartStatusFailed})
			return installedCharts, err
		}
		installedCharts = append(installedCharts, state.InstalledChart{Namespace: chart.Namespace, ChartName: installedChartName, ConnectStrings: connectStrings, Status: state.ChartStatusSucceeded})
	}

	return installedCharts, nil
}

func (d *deployer) installManifests(ctx context.Context, pkgLayout *layout.PackageLayout, component api.Component, opts DeployOptions) (_ []state.InstalledChart, err error) {
	l := logger.From(ctx)
	pkg := pkgLayout.Definition()
	tmpDir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(tmpDir))
	}()
	manifestDir, err := pkgLayout.GetComponentDir(ctx, tmpDir, component.Name, layout.ManifestsComponentDir)
	if err != nil {
		return nil, err
	}

	installedCharts := []state.InstalledChart{}
	for _, manifest := range component.Manifests {
		for idx := range manifest.Files {
			manifest.Files[idx] = layout.ManifestFileName(manifest.Name, idx)
			path := filepath.Join(manifestDir, manifest.Files[idx])
			if helpers.InvalidPath(path) {
				return installedCharts, fmt.Errorf("unable to find manifest file %s", manifest.Files[idx])
			}
			// Apply ###ZARF_VAR_*### substitution before Helm sees the file.
			if pkg.GetAPIVersion() == v1alpha1.APIVersion {
				if err := d.vc.ReplaceTextTemplate(path); err != nil {
					return installedCharts, fmt.Errorf("error templating manifest %s: %w", path, err)
				}
			}
			if manifest.EnableTemplating {
				l.Debug("start manifest template", "manifest", manifest.Name, "path", path)
				objs, err := template.NewObjects(d.vals).
					WithPackage(pkg).
					WithVariables(d.vc.GetSetVariableMap()).
					WithConstants(d.vc.GetConstants()).
					WithState(template.StateAccess{State: d.s, AccessKeys: component.StateAccess})
				if err != nil {
					return nil, err
				}
				if err := template.ApplyToFile(ctx, path, path, objs); err != nil {
					return nil, err
				}
			}
		}
		// Move kustomizations to files now, applying ###ZARF_VAR_*### substitution as well.
		for idx := range manifest.Kustomize.Files {
			kustomization := layout.KustomizationFileName(manifest.Name, idx)
			manifest.Files = append(manifest.Files, kustomization)
			if pkg.GetAPIVersion() == v1alpha1.APIVersion {
				path := filepath.Join(manifestDir, kustomization)
				if err := d.vc.ReplaceTextTemplate(path); err != nil {
					return installedCharts, fmt.Errorf("error templating kustomization %s: %w", path, err)
				}
			}
		}

		if manifest.Namespace == "" {
			// Helm gets sad when you don't provide a namespace even though we aren't using helm templating
			manifest.Namespace = corev1.NamespaceDefault
		}

		// Create a helmChart and helm cfg from a given Zarf Manifest.
		chart, helmChart, err := helm.ChartFromZarfManifest(manifest, manifestDir, pkg.Metadata.Name, component.Name)
		if err != nil {
			return installedCharts, err
		}
		helmOpts := helm.InstallUpgradeOptions{
			TakeOwnership:     opts.TakeOwnership,
			ForceConflicts:    opts.ForceConflicts,
			VariableConfig:    d.vc,
			State:             d.s,
			Cluster:           d.c,
			ConnectedDeploy:   opts.Connectivity.IsConnected(),
			Timeout:           opts.Timeout,
			Retries:           opts.Retries,
			PkgName:           pkg.Metadata.Name,
			NamespaceOverride: opts.NamespaceOverride,
			IsInteractive:     opts.IsInteractive,
		}

		// Install the chart.
		connectStrings, installedChartName, err := helm.InstallOrUpgradeChart(ctx, chart, helmChart, nil, helmOpts)
		if err != nil {
			installedCharts = append(installedCharts, state.InstalledChart{Namespace: manifest.Namespace, ChartName: installedChartName, ConnectStrings: connectStrings, Status: state.ChartStatusFailed})
			return installedCharts, err
		}
		installedCharts = append(installedCharts, state.InstalledChart{Namespace: manifest.Namespace, ChartName: installedChartName, ConnectStrings: connectStrings, Status: state.ChartStatusSucceeded})
	}

	return installedCharts, nil
}

func (d *deployer) verifyPackageIsDeployable(ctx context.Context, pkgLayout *layout.PackageLayout, skipArchitectureCheck bool) error {
	if err := verifyClusterCompatibility(ctx, d.c, pkgLayout, skipArchitectureCheck); err != nil {
		if errors.Is(err, lang.ErrUnableToCheckArch) {
			logger.From(ctx).Warn("unable to validate package architecture", "error", err)
		} else {
			return err
		}
	}

	s, err := d.c.LoadState(ctx)
	if err != nil {
		// don't return the err here as state may not yet be setup
		return nil
	}
	if !s.AgentInfo.IsConfigured() {
		return nil
	}
	return pki.CheckForExpiredCert(ctx, s.AgentInfo.TLS)
}

func setupState(ctx context.Context, c *cluster.Cluster, connected bool) (*state.State, error) {
	l := logger.From(ctx)
	// If we are touching K8s, make sure we can talk to it once per deployment
	l.Debug("loading the Zarf State from the Kubernetes cluster")

	s, err := c.LoadState(ctx)
	if err != nil {
		// We ignore not found errors in connected mode and initialize a temporary, ephemeral state
		if !connected || !kerrors.IsNotFound(err) {
			return nil, err
		}
		s = &state.State{}

		l.Info("creating the Zarf namespace")
		zarfNamespace := cluster.NewZarfManagedApplyNamespace(state.ZarfNamespaceName)
		_, err = c.Clientset.CoreV1().Namespaces().Apply(ctx, zarfNamespace, metav1.ApplyOptions{Force: true, FieldManager: cluster.FieldManagerName})
		if err != nil {
			return nil, fmt.Errorf("unable to apply the Zarf namespace: %w", err)
		}
		l.Info("This is a connected or YOLO deploy, but the cluster was already initialized with 'zarf init'. " +
			"Zarf will automatically add the label `zarf.dev/agent: ignore' to relevant resources, but resources deployed indirectly, " +
			"for instance through gitops, should set this label")
	}
	return s, nil
}

func verifyClusterCompatibility(ctx context.Context, c *cluster.Cluster, pkgLayout *layout.PackageLayout, skipArchitectureCheck bool) error {
	pkg := pkgLayout.Definition()
	// Ignore this check if the package contains no images
	if !pkg.HasImages() {
		return nil
	}

	hasImageIndex, err := pkgLayout.HasImageIndex()
	if err != nil {
		return fmt.Errorf("failed to inspect package image layout: %w", err)
	}
	if hasImageIndex {
		return nil
	}

	// Get node architectures
	nodeList, err := c.Clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return lang.ErrUnableToCheckArch
	}
	if len(nodeList.Items) == 0 {
		return lang.ErrUnableToCheckArch
	}
	archMap := map[string]bool{}
	for _, node := range nodeList.Items {
		archMap[node.Status.NodeInfo.Architecture] = true
	}
	architectures := []string{}
	for arch := range archMap {
		architectures = append(architectures, arch)
	}

	// Check if the package architecture and the cluster architecture are the same.
	if !slices.Contains(architectures, pkg.Metadata.Architecture) {
		if !skipArchitectureCheck {
			return fmt.Errorf(lang.CmdPackageDeployValidateArchitectureErr, pkg.Metadata.Architecture, strings.Join(architectures, ", "))
		}
		logger.From(ctx).Warn("Architecture mismatch allowed. The target nodes must support emulation. Intended for development and testing; not recommended for production.",
			"packageArchitecture", pkg.Metadata.Architecture, "nodeArchitectures", architectures)
	}

	return nil
}

func (d *deployer) processComponentFiles(ctx context.Context, pkgLayout *layout.PackageLayout, component api.Component) (err error) {
	l := logger.From(ctx)
	pkg := pkgLayout.Definition()
	start := time.Now()
	l.Info("copying files", "count", len(component.Files))

	tmpdir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(tmpdir))
	}()

	filesDir, err := pkgLayout.GetComponentDir(ctx, tmpdir, component.Name, layout.FilesComponentDir)
	if err != nil {
		return err
	}

	for fileIdx, file := range component.Files {
		l.Info("loading file", "name", file.Destination)

		fileLocation := filepath.Join(filesDir, layout.ComponentFileRelPath(fileIdx, file.Destination))

		// If a shasum is specified check it again on deployment as well
		if file.Checksum.IsSet() {
			l.Debug("Validating SHASUM", "file", file.Destination)
			if err := checksum.VerifyFile(fileLocation, file.Checksum.GetAlgorithm(), file.Checksum.Digest); err != nil {
				return err
			}
		}

		destination := file.Destination
		if pkg.GetAPIVersion() == v1alpha1.APIVersion {
			destination = strings.Replace(destination, "###ZARF_TEMP###", d.runtimeDir, 1)
		} else if strings.Contains(destination, "{{") {
			// Resolve the injector destination without enabling templating on its binary contents.
			objs := template.Objects{"Runtime": map[string]string{"TempDir": d.runtimeDir}}
			destination, err = template.Apply(ctx, destination, objs)
			if err != nil {
				return fmt.Errorf("unable to template file destination %q: %w", file.Destination, err)
			}
		}
		target, err := config.GetAbsHomePath(destination)
		if err != nil {
			return err
		}
		file.Destination = target

		if pkg.GetAPIVersion() == v1alpha1.APIVersion || file.EnableTemplating {
			fileList := []string{}
			if helpers.IsDir(fileLocation) {
				files, err := helpers.RecursiveFileList(fileLocation, nil, false)
				if err != nil {
					return err
				}
				fileList = append(fileList, files...)
			} else {
				fileList = append(fileList, fileLocation)
			}

			for _, subFile := range fileList {
				if pkg.GetAPIVersion() == v1alpha1.APIVersion {
					// Check if the file looks like a text file
					isText, err := helpers.IsTextFile(subFile)
					if err != nil {
						return err
					}

					// If the file is a text file, template it
					if isText {
						l.Debug("template file", "name", file.Destination)
						if err := d.vc.ReplaceTextTemplate(subFile); err != nil {
							return fmt.Errorf("unable to template file %s: %w", subFile, err)
						}
					}
				}
				// If the file has go-templating enabled, apply templates.
				if file.EnableTemplating {
					l.Debug("templates enabled, processing file", "name", file.Destination)
					objs, err := template.NewObjects(d.vals).
						WithPackage(pkg).
						WithVariables(d.vc.GetSetVariableMap()).
						WithConstants(d.vc.GetConstants()).
						WithState(template.StateAccess{State: d.s, AccessKeys: component.StateAccess})
					if err != nil {
						return err
					}
					err = template.ApplyToFile(ctx, subFile, subFile, objs)
					if err != nil {
						return err
					}
				}
			}
		}

		// Copy the file to the destination
		l.Debug("saving file", "name", file.Destination)
		err = helpers.CreatePathAndCopy(fileLocation, file.Destination)
		if err != nil {
			return fmt.Errorf("unable to copy file %s to %s: %w", fileLocation, file.Destination, err)
		}

		// Loop over all symlinks and create them
		for _, link := range file.Symlinks {
			// Try to remove the filepath if it exists
			if err := os.RemoveAll(link); err != nil {
				return fmt.Errorf("failed to existing file at symlink location %s: %w", link, err)
			}
			// Make sure the parent directory exists
			if err := helpers.CreateParentDirectory(link); err != nil {
				return fmt.Errorf("failed to create parent directory for %s: %w", link, err)
			}
			// Create the symlink
			err := os.Symlink(file.Destination, link)
			if err != nil {
				return fmt.Errorf("unable to create symlink %s->%s: %w", link, file.Destination, err)
			}
		}
	}

	l.Debug("done copying files", "duration", time.Since(start))

	return nil
}
