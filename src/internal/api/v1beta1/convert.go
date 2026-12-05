// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package v1beta1 contains functions for converting between the public v1beta1 Zarf package and the internal generic representation.
package v1beta1

import (
	"maps"
	"strings"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
)

// PackageFromV1beta1 converts a v1beta1 Package to the internal generic representation.
func PackageFromV1beta1(pkg v1beta1.Package) api.Package {
	g := api.Package{
		APIVersion: pkg.APIVersion,
		Kind:       api.PackageKind(pkg.Kind),
		Metadata:   metadataToGeneric(pkg.Metadata),
		Build: api.BuildData{
			Hostname:            pkg.Build.Hostname,
			User:                pkg.Build.User,
			Architecture:        pkg.Build.Architecture,
			Timestamp:           pkg.Build.Timestamp,
			Version:             pkg.Build.Version,
			Migrations:          pkg.Build.Migrations,
			RegistryOverrides:   pkg.Build.RegistryOverrides,
			Flavor:              pkg.Build.Flavor,
			Signed:              pkg.Build.Signed,
			ProvenanceFiles:     pkg.Build.ProvenanceFiles,
			AggregateChecksum:   pkg.Build.AggregateChecksum,
			VersionRequirements: VersionRequirementsToGeneric(pkg.Build.VersionRequirements),
			Images:              imageObservationsToGeneric(pkg.Build.Images),
		},
		Values: api.Values{
			Files:  pkg.Values.Files,
			Schema: pkg.Values.Schema,
		},
		Attachments: pkg.Attachments,
	}
	if pkg.Build.Differential != nil {
		g.Build.Differential = &api.Differential{
			FromVersion: pkg.Build.Differential.FromVersion,
		}
	}

	for _, c := range pkg.Components {
		g.Components = append(g.Components, componentToGeneric(c))
	}

	return g
}

// VersionRequirementsToGeneric converts v1beta1 minimum-version requirements to the operational model.
func VersionRequirementsToGeneric(requirements []v1beta1.VersionRequirement) []api.VersionRequirement {
	if len(requirements) == 0 {
		return nil
	}
	converted := make([]api.VersionRequirement, 0, len(requirements))
	for _, requirement := range requirements {
		converted = append(converted, api.VersionRequirement{
			Version: requirement.Version,
			Reason:  requirement.Reason,
		})
	}
	return converted
}

func imageManifestsToGeneric(manifests []v1beta1.ImageManifest) []api.ImageManifest {
	if len(manifests) == 0 {
		return nil
	}
	converted := make([]api.ImageManifest, 0, len(manifests))
	for _, m := range manifests {
		converted = append(converted, api.ImageManifest{
			Platform: api.ImagePlatform{OS: m.Platform.OS, Architecture: m.Platform.Architecture},
			Digest:   m.Digest,
		})
	}
	return converted
}

func imageManifestsFromGeneric(manifests []api.ImageManifest) []v1beta1.ImageManifest {
	if len(manifests) == 0 {
		return nil
	}
	converted := make([]v1beta1.ImageManifest, 0, len(manifests))
	for _, m := range manifests {
		converted = append(converted, v1beta1.ImageManifest{
			Platform: v1beta1.ImagePlatform{OS: m.Platform.OS, Architecture: m.Platform.Architecture},
			Digest:   m.Digest,
		})
	}
	return converted
}

func imageObservationsToGeneric(observations []v1beta1.ImageObservation) []api.ImageObservation {
	if len(observations) == 0 {
		return nil
	}
	converted := make([]api.ImageObservation, 0, len(observations))
	for _, o := range observations {
		converted = append(converted, api.ImageObservation{
			Component: o.Component,
			Reference: o.Reference,
			Platform:  api.ImagePlatform{OS: o.Platform.OS, Architecture: o.Platform.Architecture},
			Digest:    o.Digest,
		})
	}
	return converted
}

func imageObservationsFromGeneric(observations []api.ImageObservation) []v1beta1.ImageObservation {
	if len(observations) == 0 {
		return nil
	}
	converted := make([]v1beta1.ImageObservation, 0, len(observations))
	for _, o := range observations {
		converted = append(converted, v1beta1.ImageObservation{
			Component: o.Component,
			Reference: o.Reference,
			Platform:  v1beta1.ImagePlatform{OS: o.Platform.OS, Architecture: o.Platform.Architecture},
			Digest:    o.Digest,
		})
	}
	return converted
}

func metadataToGeneric(m v1beta1.PackageMetadata) api.PackageMetadata {
	return api.PackageMetadata{
		Name:                     m.Name,
		Description:              m.Description,
		Version:                  m.Version,
		Uncompressed:             m.Uncompressed,
		Architecture:             m.Architecture,
		Annotations:              maps.Clone(m.Annotations),
		PreventNamespaceOverride: m.PreventNamespaceOverride,
	}
}

func componentToGeneric(c v1beta1.Component) api.Component {
	gc := api.Component{
		Name:         c.Name,
		Description:  c.Description,
		Optional:     c.Optional,
		Service:      api.Service{Name: api.ServiceName(c.Service.Name)},
		Repositories: repositoriesToGeneric(c.Repositories),
		StateAccess:  stateAccessToGeneric(c.StateAccess),
		Selector: api.ComponentSelector{
			Architecture: c.Selector.Architecture,
			Flavor:       c.Selector.Flavor,
		},
		Target: api.ComponentTarget{
			OS: c.Target.OS,
		},
		Import:  importToGeneric(c.Import),
		Actions: actionsToGeneric(c.Actions),
	}

	for _, m := range c.Manifests {
		gc.Manifests = append(gc.Manifests, manifestToGeneric(m))
	}

	for _, ch := range c.Charts {
		gc.Charts = append(gc.Charts, chartToGeneric(ch))
	}

	for _, f := range c.Files {
		gc.Files = append(gc.Files, api.File{
			Source:           f.Source,
			Checksum:         api.ParseFileChecksum(f.Checksum),
			Destination:      f.Destination,
			Executable:       f.Executable,
			Symlinks:         f.Symlinks,
			ExtractPath:      f.ExtractPath,
			EnableTemplating: f.EnableTemplating,
		})
	}

	for _, img := range c.Images {
		gc.Images = append(gc.Images, api.Image{
			ID:        img.ID,
			Name:      img.Name,
			Source:    api.ImageSource(img.Source),
			Manifests: imageManifestsToGeneric(img.Manifests),
		})
	}

	for _, ia := range c.ImageArchives {
		archive := api.ImageArchive{Path: ia.Path}
		for _, image := range ia.Images {
			archive.Images = append(archive.Images, api.ArchiveImage{Name: image.Name, ID: image.ID})
		}
		gc.ImageArchives = append(gc.ImageArchives, archive)
	}

	return gc
}

func importToGeneric(imp v1beta1.ComponentImport) api.ComponentImport {
	out := api.ComponentImport{}
	for _, l := range imp.Local {
		out.Local = append(out.Local, api.ComponentImportLocal{Path: l.Path})
	}
	for _, r := range imp.Remote {
		out.Remote = append(out.Remote, api.ComponentImportRemote{URL: r.URL})
	}
	return out
}

func manifestToGeneric(m v1beta1.Manifest) api.Manifest {
	gm := api.Manifest{
		Name:             m.Name,
		Namespace:        m.Namespace,
		Files:            m.Files,
		SkipWait:         m.SkipWait,
		ServerSideApply:  api.ServerSideApplyMode(m.ServerSideApply),
		EnableTemplating: m.EnableTemplating,
		Kustomize: api.KustomizeManifest{
			Files:             m.Kustomize.Files,
			AllowAnyDirectory: m.Kustomize.AllowAnyDirectory,
			EnablePlugins:     m.Kustomize.EnablePlugins,
		},
	}
	return gm
}

func chartToGeneric(ch v1beta1.Chart) api.Chart {
	gc := api.Chart{
		Name:                 ch.Name,
		Namespace:            ch.Namespace,
		ReleaseName:          ch.ReleaseName,
		ValuesFiles:          valuesFilesToGeneric(ch.ValuesFiles),
		SkipSchemaValidation: ch.SkipSchemaValidation,
		ServerSideApply:      api.ServerSideApplyMode(ch.ServerSideApply),
		SkipWait:             ch.SkipWait,
	}

	if ch.HelmRepository != nil {
		gc.HelmRepository = &api.HelmRepositorySource{
			Name:    ch.HelmRepository.Name,
			URL:     ch.HelmRepository.URL,
			Version: ch.HelmRepository.Version,
		}
	}
	if ch.Git != nil {
		gc.Git = &api.GitSource{
			URL:  ch.Git.URL,
			Path: ch.Git.Path,
			Ref:  gitRefToGeneric(ch.Git.Ref),
		}
	}
	if ch.Local != nil {
		gc.Local = &api.LocalSource{Path: ch.Local.Path}
	}
	if ch.OCI != nil {
		gc.OCI = &api.OCISource{
			URL: ch.OCI.URL,
			Ref: ociRefToGeneric(ch.OCI.Ref),
		}
	}

	for _, v := range ch.Values {
		gc.Values = append(gc.Values, api.ChartValue{
			SourcePath:   v.SourcePath,
			TargetPath:   v.TargetPath,
			ExcludePaths: v.ExcludePaths,
		})
	}

	return gc
}

func actionsToGeneric(a v1beta1.ComponentActions) api.ComponentActions {
	return api.ComponentActions{
		OnCreate: actionSetToGeneric(a.OnCreate),
		OnDeploy: actionSetToGeneric(a.OnDeploy),
		OnRemove: actionSetToGeneric(a.OnRemove),
	}
}

func actionSetToGeneric(s v1beta1.ComponentActionSet) api.ActionSet {
	return api.ActionSet{
		Defaults:  actionDefaultsToGeneric(s.Defaults),
		Before:    actionSliceToGeneric(s.Before),
		OnSuccess: actionSliceToGeneric(s.OnSuccess),
		OnFailure: actionSliceToGeneric(s.OnFailure),
	}
}

func actionDefaultsToGeneric(d *v1beta1.ComponentActionDefaults) api.ActionDefaults {
	if d == nil {
		return api.ActionDefaults{}
	}
	return api.ActionDefaults{
		Silent:          d.Silent,
		MaxTotalSeconds: int(d.MaxTotalSeconds),
		Retries:         int(d.Retries),
		Dir:             d.Dir,
		Env:             d.Env,
		Shell: api.Shell{
			Windows: d.Shell.Windows,
			Linux:   d.Shell.Linux,
			Darwin:  d.Shell.Darwin,
		},
	}
}

func actionSliceToGeneric(actions []v1beta1.ComponentAction) []api.Action {
	var out []api.Action
	for _, a := range actions {
		out = append(out, actionToGeneric(a))
	}
	return out
}

func actionToGeneric(a v1beta1.ComponentAction) api.Action {
	ga := api.Action{
		Silent:           a.Silent,
		MaxTotalSeconds:  int32PointerToIntPointer(a.MaxTotalSeconds),
		Retries:          int32PointerToIntPointer(a.Retries),
		Dir:              a.Dir,
		Env:              a.Env,
		Cmd:              a.Cmd,
		Description:      a.Description,
		Wait:             waitToGeneric(a.Wait),
		EnableTemplating: a.EnableTemplating,
	}

	for _, sv := range a.SetValues {
		ga.SetValues = append(ga.SetValues, api.SetValue{
			Key:  sv.Key,
			Type: api.SetValueType(sv.Type),
		})
	}

	if a.Shell != nil {
		ga.Shell = &api.Shell{
			Windows: a.Shell.Windows,
			Linux:   a.Shell.Linux,
			Darwin:  a.Shell.Darwin,
		}
	}

	return ga
}

func waitToGeneric(w *v1beta1.ComponentActionWait) *api.ActionWait {
	if w == nil {
		return nil
	}
	gw := &api.ActionWait{}
	if w.Cluster != nil {
		gw.Cluster = &api.ActionWaitCluster{
			Kind:      w.Cluster.Kind,
			Name:      w.Cluster.Name,
			Namespace: w.Cluster.Namespace,
			Condition: api.WaitCondition{Expression: w.Cluster.Condition, Default: api.WaitForReadiness},
		}
	}
	if w.Network != nil {
		gw.Network = &api.ActionWaitNetwork{
			Protocol: w.Network.Protocol,
			Address:  w.Network.Address,
			Code:     int(w.Network.Code),
		}
	}
	return gw
}

// PackageToV1beta1 converts the internal generic representation to a v1beta1 Package.
func PackageToV1beta1(g api.Package) v1beta1.Package {
	pkg := v1beta1.Package{
		APIVersion:  v1beta1.APIVersion,
		Kind:        v1beta1.PackageKind(g.Kind),
		Metadata:    metadataFromGeneric(g.Metadata),
		Build:       buildFromGeneric(g.Build),
		Values:      v1beta1.Values{Files: g.Values.Files, Schema: g.Values.Schema},
		Attachments: g.Attachments,
	}

	if pkg.Kind == "" {
		pkg.Kind = v1beta1.ZarfPackageConfig
	}

	for _, c := range g.Components {
		pkg.Components = append(pkg.Components, componentFromGeneric(c))
	}

	return pkg
}

func metadataFromGeneric(m api.PackageMetadata) v1beta1.PackageMetadata {
	meta := v1beta1.PackageMetadata{
		Name:                     m.Name,
		Description:              m.Description,
		Version:                  m.Version,
		Uncompressed:             m.Uncompressed,
		Architecture:             m.Architecture,
		Annotations:              maps.Clone(m.Annotations),
		PreventNamespaceOverride: m.PreventNamespaceOverride,
	}
	for key, value := range map[string]string{
		"url":           m.URL,
		"image":         m.Image,
		"authors":       m.Authors,
		"documentation": m.Documentation,
		"source":        m.Source,
		"vendor":        m.Vendor,
	} {
		if value == "" {
			continue
		}
		if meta.Annotations == nil {
			meta.Annotations = make(map[string]string)
		}
		if _, exists := meta.Annotations[key]; !exists {
			meta.Annotations[key] = value
		}
	}
	return meta
}

func buildFromGeneric(b api.BuildData) v1beta1.BuildData {
	out := v1beta1.BuildData{
		Hostname:          b.Hostname,
		User:              b.User,
		Architecture:      b.Architecture,
		Timestamp:         b.Timestamp,
		Version:           b.Version,
		Migrations:        b.Migrations,
		RegistryOverrides: b.RegistryOverrides,
		Flavor:            b.Flavor,
		Signed:            b.Signed,
		ProvenanceFiles:   b.ProvenanceFiles,
	}
	if b.Differential != nil {
		out.Differential = &v1beta1.Differential{
			FromVersion: b.Differential.FromVersion,
		}
	}

	out.AggregateChecksum = b.AggregateChecksum
	out.Images = imageObservationsFromGeneric(b.Images)

	for _, vr := range b.VersionRequirements {
		out.VersionRequirements = append(out.VersionRequirements, v1beta1.VersionRequirement{
			Version: vr.Version,
			Reason:  vr.Reason,
		})
	}

	return out
}

func componentFromGeneric(c api.Component) v1beta1.Component {
	bc := v1beta1.Component{
		Name:        c.Name,
		Description: c.Description,
		Optional:    c.Optional,
		Selector: v1beta1.ComponentSelector{
			Architecture: c.Selector.Architecture,
			Flavor:       c.Selector.Flavor,
		},
		ComponentSpec: v1beta1.ComponentSpec{
			Repositories: repositoriesFromGeneric(c.Repositories),
			StateAccess:  stateAccessFromGeneric(c.StateAccess),
			Target: v1beta1.ComponentTarget{
				OS: c.Target.OS,
			},
			Import:  importFromGeneric(c.Import),
			Service: v1beta1.Service{Name: v1beta1.ServiceName(c.Service.Name)},
			Actions: actionsFromGeneric(c.Actions),
		},
	}

	for _, m := range c.Manifests {
		bc.Manifests = append(bc.Manifests, manifestFromGeneric(m))
	}

	for _, ch := range c.Charts {
		bc.Charts = append(bc.Charts, chartFromGeneric(ch))
	}

	for _, f := range c.Files {
		bc.Files = append(bc.Files, v1beta1.File{
			Source:           f.Source,
			Checksum:         f.Checksum.String(),
			Destination:      f.Destination,
			Executable:       f.Executable,
			Symlinks:         f.Symlinks,
			ExtractPath:      f.ExtractPath,
			EnableTemplating: f.EnableTemplating,
		})
	}

	for _, img := range c.Images {
		source := img.Source
		if source == api.ImageSourceRegistryDaemonFallback {
			// The v1beta1 schema has no fallback source; its default is registry.
			source = api.ImageSourceRegistry
		}
		bc.Images = append(bc.Images, v1beta1.Image{
			ID:        img.ID,
			Name:      img.Name,
			Source:    v1beta1.ImageSource(source),
			Manifests: imageManifestsFromGeneric(img.Manifests),
		})
	}

	for _, ia := range c.ImageArchives {
		archive := v1beta1.ImageArchive{Path: ia.Path}
		for _, image := range ia.Images {
			archive.Images = append(archive.Images, v1beta1.ArchiveImage{Name: image.Name, ID: image.ID})
		}
		bc.ImageArchives = append(bc.ImageArchives, archive)
	}

	// Convert v1alpha1 HealthChecks into onDeploy onSuccess wait actions.
	for _, hc := range c.HealthChecks {
		bc.Actions.OnDeploy.OnSuccess = append(bc.Actions.OnDeploy.OnSuccess, v1beta1.ComponentAction{
			Wait: &v1beta1.ComponentActionWait{
				Cluster: &v1beta1.ComponentActionWaitCluster{
					Kind:      healthCheckKind(hc.Kind, hc.APIVersion),
					Name:      hc.Name,
					Namespace: hc.Namespace,
				},
			},
		})
	}

	return bc
}

func importFromGeneric(imp api.ComponentImport) v1beta1.ComponentImport {
	out := v1beta1.ComponentImport{}
	for _, l := range imp.Local {
		out.Local = append(out.Local, v1beta1.ComponentImportLocal{Path: l.Path})
	}
	for _, r := range imp.Remote {
		out.Remote = append(out.Remote, v1beta1.ComponentImportRemote{URL: r.URL})
	}
	return out
}

func manifestFromGeneric(m api.Manifest) v1beta1.Manifest {
	bm := v1beta1.Manifest{
		Name:             m.Name,
		Namespace:        m.Namespace,
		Files:            m.Files,
		SkipWait:         m.SkipWait,
		ServerSideApply:  v1beta1.ServerSideApplyMode(m.ServerSideApply),
		EnableTemplating: m.EnableTemplating,
		Kustomize: v1beta1.KustomizeManifest{
			Files:             m.Kustomize.Files,
			AllowAnyDirectory: m.Kustomize.AllowAnyDirectory,
			EnablePlugins:     m.Kustomize.EnablePlugins,
		},
	}
	return bm
}

func chartFromGeneric(ch api.Chart) v1beta1.Chart {
	bc := v1beta1.Chart{
		Name:                 ch.Name,
		Namespace:            ch.Namespace,
		ReleaseName:          ch.ReleaseName,
		ValuesFiles:          valuesFilesFromGeneric(ch.ValuesFiles),
		SkipSchemaValidation: ch.SkipSchemaValidation,
		ServerSideApply:      v1beta1.ServerSideApplyMode(ch.ServerSideApply),
		SkipWait:             ch.SkipWait,
		Values:               chartValuesFromGeneric(ch.Values),
	}

	// The operational model has a single structured chart source.
	switch {
	case ch.HelmRepository != nil:
		bc.HelmRepository = &v1beta1.HelmRepositorySource{
			Name:    ch.HelmRepository.Name,
			URL:     ch.HelmRepository.URL,
			Version: ch.HelmRepository.Version,
		}
	case ch.Git != nil:
		bc.Git = &v1beta1.GitSource{
			URL:  ch.Git.URL,
			Path: ch.Git.Path,
			Ref:  gitRefFromGeneric(ch.Git.Ref),
		}
	case ch.Local != nil:
		bc.Local = &v1beta1.LocalSource{Path: ch.Local.Path}
	case ch.OCI != nil:
		bc.OCI = &v1beta1.OCISource{
			URL: ch.OCI.URL,
			Ref: ociRefFromGeneric(ch.OCI.Ref),
		}
	}

	return bc
}

func chartValuesFromGeneric(vals []api.ChartValue) []v1beta1.ChartValue {
	var out []v1beta1.ChartValue
	for _, v := range vals {
		out = append(out, v1beta1.ChartValue{
			SourcePath:   v.SourcePath,
			TargetPath:   v.TargetPath,
			ExcludePaths: v.ExcludePaths,
		})
	}
	return out
}

func valuesFilesToGeneric(vfs []v1beta1.ValuesFile) []api.ValuesFile {
	var out []api.ValuesFile
	for _, vf := range vfs {
		out = append(out, api.ValuesFile{Path: vf.Path, EnableTemplating: vf.EnableTemplating})
	}
	return out
}

func valuesFilesFromGeneric(vfs []api.ValuesFile) []v1beta1.ValuesFile {
	var out []v1beta1.ValuesFile
	for _, vf := range vfs {
		out = append(out, v1beta1.ValuesFile{Path: vf.Path, EnableTemplating: vf.EnableTemplating})
	}
	return out
}

func actionsFromGeneric(a api.ComponentActions) v1beta1.ComponentActions {
	return v1beta1.ComponentActions{
		OnCreate: actionSetFromGeneric(a.OnCreate),
		OnDeploy: actionSetFromGeneric(a.OnDeploy),
		OnRemove: actionSetFromGeneric(a.OnRemove),
	}
}

func actionSetFromGeneric(s api.ActionSet) v1beta1.ComponentActionSet {
	return v1beta1.ComponentActionSet{
		Defaults: actionDefaultsFromGeneric(s.Defaults),
		Before:   actionSliceFromGeneric(s.Before),
		// v1beta1 has no After hook; fold the v1alpha1-preserved After actions into OnSuccess.
		OnSuccess: append(actionSliceFromGeneric(s.After), actionSliceFromGeneric(s.OnSuccess)...),
		OnFailure: actionSliceFromGeneric(s.OnFailure),
	}
}

func actionDefaultsFromGeneric(d api.ActionDefaults) *v1beta1.ComponentActionDefaults {
	if !d.Silent && d.MaxTotalSeconds == 0 && d.Retries == 0 && d.Dir == "" && len(d.Env) == 0 && d.Shell == (api.Shell{}) {
		return nil
	}
	defaults := &v1beta1.ComponentActionDefaults{
		Silent:          d.Silent,
		MaxTotalSeconds: int32(d.MaxTotalSeconds),
		Retries:         int32(d.Retries),
		Dir:             d.Dir,
		Env:             d.Env,
		Shell: v1beta1.Shell{
			Windows: d.Shell.Windows,
			Linux:   d.Shell.Linux,
			Darwin:  d.Shell.Darwin,
		},
	}
	return defaults
}

func actionSliceFromGeneric(actions []api.Action) []v1beta1.ComponentAction {
	var out []v1beta1.ComponentAction
	for _, a := range actions {
		out = append(out, actionFromGeneric(a))
	}
	return out
}

func actionFromGeneric(a api.Action) v1beta1.ComponentAction {
	ba := v1beta1.ComponentAction{
		Silent:           a.Silent,
		MaxTotalSeconds:  intPointerToInt32Pointer(a.MaxTotalSeconds),
		Retries:          intPointerToInt32Pointer(a.Retries),
		Dir:              a.Dir,
		Env:              a.Env,
		Cmd:              a.Cmd,
		Description:      a.Description,
		Wait:             waitFromGeneric(a.Wait),
		EnableTemplating: a.EnableTemplating,
	}

	for _, sv := range a.SetValues {
		ba.SetValues = append(ba.SetValues, v1beta1.SetValue{
			Key:  sv.Key,
			Type: v1beta1.SetValueType(sv.Type),
		})
	}

	if a.Shell != nil {
		ba.Shell = &v1beta1.Shell{
			Windows: a.Shell.Windows,
			Linux:   a.Shell.Linux,
			Darwin:  a.Shell.Darwin,
		}
	}

	return ba
}

func waitFromGeneric(w *api.ActionWait) *v1beta1.ComponentActionWait {
	if w == nil {
		return nil
	}
	bw := &v1beta1.ComponentActionWait{}
	if w.Cluster != nil {
		condition := w.Cluster.Condition.Expression
		if condition == "" && w.Cluster.Condition.Default == api.WaitForExistence {
			condition = "exists"
		}
		bw.Cluster = &v1beta1.ComponentActionWaitCluster{
			Kind:      w.Cluster.Kind,
			Name:      w.Cluster.Name,
			Namespace: w.Cluster.Namespace,
			Condition: condition,
		}
	}
	if w.Network != nil {
		bw.Network = &v1beta1.ComponentActionWaitNetwork{
			Protocol: w.Network.Protocol,
			Address:  w.Network.Address,
			Code:     int32(w.Network.Code),
		}
	}
	return bw
}

func int32PointerToIntPointer(in *int32) *int {
	if in == nil {
		return nil
	}
	out := int(*in)
	return &out
}

func intPointerToInt32Pointer(in *int) *int32 {
	if in == nil {
		return nil
	}
	out := int32(*in)
	return &out
}

// healthCheckKind returns the wait-for kind string for a v1alpha1 health check.
// For resources with a group (e.g. APIVersion "apps/v1"), the format is <kind>.<version>.<group>.
// For core resources with no group (e.g. APIVersion "v1"), the kind is returned as-is.
func healthCheckKind(kind, apiVersion string) string {
	group, version, found := strings.Cut(apiVersion, "/")
	if !found {
		return kind
	}
	return kind + "." + version + "." + group
}

func repositoriesToGeneric(in []v1beta1.Repository) []api.Repository {
	var out []api.Repository
	for _, r := range in {
		gr := api.Repository{URL: r.URL}
		if r.Ref != nil {
			gr.Ref = &api.GitRef{
				Tag:    r.Ref.Tag,
				Branch: r.Ref.Branch,
				Commit: r.Ref.Commit,
			}
		}
		out = append(out, gr)
	}
	return out
}

func repositoriesFromGeneric(in []api.Repository) []v1beta1.Repository {
	var out []v1beta1.Repository
	for _, r := range in {
		br := v1beta1.Repository{URL: r.URL}
		if r.Ref != nil {
			br.Ref = &v1beta1.GitRef{
				Tag:    r.Ref.Tag,
				Branch: r.Ref.Branch,
				Commit: r.Ref.Commit,
			}
		}
		out = append(out, br)
	}
	return out
}

func stateAccessToGeneric(in []v1beta1.StateAccessKey) []api.StateAccessKey {
	var out []api.StateAccessKey
	for _, s := range in {
		out = append(out, api.StateAccessKey(s))
	}
	return out
}

func stateAccessFromGeneric(in []api.StateAccessKey) []v1beta1.StateAccessKey {
	var out []v1beta1.StateAccessKey
	for _, s := range in {
		out = append(out, v1beta1.StateAccessKey(s))
	}
	return out
}

func gitRefToGeneric(ref v1beta1.GitRef) *api.GitRef {
	if ref == (v1beta1.GitRef{}) {
		return nil
	}
	return &api.GitRef{
		Tag:    ref.Tag,
		Branch: ref.Branch,
		Commit: ref.Commit,
	}
}

func gitRefFromGeneric(ref *api.GitRef) v1beta1.GitRef {
	if ref == nil {
		return v1beta1.GitRef{}
	}
	return v1beta1.GitRef{
		Tag:    ref.Tag,
		Branch: ref.Branch,
		Commit: ref.Commit,
	}
}

func ociRefToGeneric(ref v1beta1.OCIRef) *api.OCIRef {
	if ref == (v1beta1.OCIRef{}) {
		return nil
	}
	return &api.OCIRef{
		Tag:    ref.Tag,
		Digest: ref.Digest,
	}
}

func ociRefFromGeneric(ref *api.OCIRef) v1beta1.OCIRef {
	if ref == nil {
		return v1beta1.OCIRef{}
	}
	return v1beta1.OCIRef{
		Tag:    ref.Tag,
		Digest: ref.Digest,
	}
}
