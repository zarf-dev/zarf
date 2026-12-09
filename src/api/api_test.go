// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
)

func TestKnownAPIVersions(t *testing.T) {
	t.Parallel()

	require.Equal(t, []string{v1alpha1.APIVersion, v1beta1.APIVersion}, api.KnownAPIVersions())
}

func TestPackageGetAPIVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		apiVersion string
		want       string
	}{
		{
			name: "defaults omitted version to v1alpha1",
			want: v1alpha1.APIVersion,
		},
		{
			name:       "preserves specified version",
			apiVersion: v1beta1.APIVersion,
			want:       v1beta1.APIVersion,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, api.Package{APIVersion: tt.apiVersion}.GetAPIVersion())
		})
	}
}

func TestFileChecksumIsSet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		checksum api.FileChecksum
		want     bool
	}{
		{name: "omitted checksum"},
		{name: "algorithm without digest", checksum: api.ParseFileChecksum("sha256:"), want: true},
		{name: "digest without algorithm", checksum: api.FileChecksum{Digest: "abc123"}, want: true},
		{name: "algorithm and digest", checksum: api.FileChecksum{Algorithm: api.ChecksumSHA512, Digest: "abc123"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.checksum.IsSet())
		})
	}
}

func TestPackageIsSBOMAble(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pkg  api.Package
		want bool
	}{
		{
			name: "returns false without SBOM-able content",
			pkg: api.Package{Components: []api.Component{{
				Charts:       []api.Chart{{Name: "chart"}},
				Manifests:    []api.Manifest{{Name: "manifest"}},
				Repositories: []api.Repository{{URL: "https://example.com/repo.git"}},
			}}},
		},
		{
			name: "returns true for images",
			pkg:  api.Package{Components: []api.Component{{Images: []api.Image{{Name: "registry.example/app:1.0.0"}}}}},
			want: true,
		},
		{
			name: "returns true for image archives",
			pkg:  api.Package{Components: []api.Component{{ImageArchives: []api.ImageArchive{{Path: "images.tar"}}}}},
			want: true,
		},
		{
			name: "returns true for files",
			pkg:  api.Package{Components: []api.Component{{Files: []api.File{{Source: "app.txt"}}}}},
			want: true,
		},
		{
			name: "returns true for data injections",
			pkg:  api.Package{Components: []api.Component{{DataInjections: []api.ZarfDataInjection{{Source: "data"}}}}},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.pkg.IsSBOMAble())
		})
	}
}

func TestPackageIsInitConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		kind api.PackageKind
		want bool
	}{
		{name: "returns true for init config", kind: api.ZarfInitConfig, want: true},
		{name: "returns false for package config", kind: api.ZarfPackageConfig},
		{name: "returns false when omitted"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, api.Package{Kind: tt.kind}.IsInitConfig())
		})
	}
}

func TestPackageHasImages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pkg  api.Package
		want bool
	}{
		{
			name: "returns false without images",
			pkg:  api.Package{Components: []api.Component{{}}},
		},
		{
			name: "finds direct images",
			pkg:  api.Package{Components: []api.Component{{Images: []api.Image{{Name: "registry.example/app:1.0.0"}}}}},
			want: true,
		},
		{
			name: "finds image archives",
			pkg:  api.Package{Components: []api.Component{{ImageArchives: []api.ImageArchive{{Path: "images.tar"}}}}},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.pkg.HasImages())
		})
	}
}

func TestComponentRequiresCluster(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		component api.Component
		want      bool
	}{
		{name: "does not require a cluster without cluster resources"},
		{name: "images require a cluster", component: api.Component{Images: []api.Image{{Name: "registry.example/app:1.0.0"}}}, want: true},
		{name: "image archives require a cluster", component: api.Component{ImageArchives: []api.ImageArchive{{Path: "images.tar"}}}, want: true},
		{name: "charts require a cluster", component: api.Component{Charts: []api.Chart{{Name: "chart"}}}, want: true},
		{name: "manifests require a cluster", component: api.Component{Manifests: []api.Manifest{{Name: "manifest"}}}, want: true},
		{name: "repositories require a cluster", component: api.Component{Repositories: []api.Repository{{URL: "https://example.com/repo.git"}}}, want: true},
		{name: "data injections require a cluster", component: api.Component{DataInjections: []api.ZarfDataInjection{{}}}, want: true},
		{name: "health checks require a cluster", component: api.Component{HealthChecks: []api.NamespacedObjectKindReference{{}}}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.component.RequiresCluster())
		})
	}
}

func TestComponentGetImages(t *testing.T) {
	t.Parallel()

	component := api.Component{
		Images: []api.Image{{Name: "registry.example/direct:1.0.0"}},
		ImageArchives: []api.ImageArchive{
			{Path: "first.tar", Images: []api.ArchiveImage{{Name: "registry.example/first:1.0.0"}}},
			{Path: "second.tar", Images: []api.ArchiveImage{{Name: "registry.example/second:1.0.0"}, {Name: "registry.example/third:1.0.0"}}},
		},
	}

	require.Equal(t, []string{
		"registry.example/direct:1.0.0",
		"registry.example/first:1.0.0",
		"registry.example/second:1.0.0",
		"registry.example/third:1.0.0",
	}, component.GetImages())
	require.Empty(t, api.Component{}.GetImages())
}

func TestChartAccessors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		chart              api.Chart
		wantSourceURL      string
		wantLocalPath      string
		wantRepositoryName string
		wantGitPath        string
		wantApply          api.ServerSideApplyMode
	}{
		{
			name:               "helm repository source",
			chart:              api.Chart{HelmRepository: &api.HelmRepositorySource{Name: "upstream", URL: "https://charts.example.com", Version: "1.0.0"}},
			wantSourceURL:      "https://charts.example.com",
			wantRepositoryName: "upstream",
			wantApply:          api.ServerSideApplyAuto,
		},
		{
			name:          "git source",
			chart:         api.Chart{Git: &api.GitSource{URL: "https://example.com/repo.git", Path: "charts/app"}},
			wantSourceURL: "https://example.com/repo.git",
			wantGitPath:   "charts/app",
			wantApply:     api.ServerSideApplyAuto,
		},
		{
			name:          "OCI source",
			chart:         api.Chart{OCI: &api.OCISource{URL: "oci://registry.example/charts/app"}, ServerSideApply: api.ServerSideApplyEnabled},
			wantSourceURL: "oci://registry.example/charts/app",
			wantApply:     api.ServerSideApplyEnabled,
		},
		{
			name:          "local source",
			chart:         api.Chart{Local: &api.LocalSource{Path: "charts/app"}},
			wantLocalPath: "charts/app",
			wantApply:     api.ServerSideApplyAuto,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.wantSourceURL, tt.chart.SourceURL())
			require.Equal(t, tt.wantLocalPath, tt.chart.LocalPath())
			require.Equal(t, tt.wantRepositoryName, tt.chart.RepositoryName())
			require.Equal(t, tt.wantGitPath, tt.chart.GitPath())
			require.Equal(t, tt.wantApply, tt.chart.GetServerSideApply())
		})
	}
}

func TestManifestGetServerSideApply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value api.ServerSideApplyMode
		want  api.ServerSideApplyMode
	}{
		{name: "defaults to auto", want: api.ServerSideApplyAuto},
		{name: "returns configured strategy", value: api.ServerSideApplyDisabled, want: api.ServerSideApplyDisabled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, api.Manifest{ServerSideApply: tt.value}.GetServerSideApply())
		})
	}
}

func TestPackageComponentSelectionIsIsolated(t *testing.T) {
	t.Parallel()

	var pkg api.Package
	initial, applied := pkg.ComponentSelectors()
	require.Empty(t, initial)
	require.False(t, applied)
	require.False(t, pkg.HasComponentSelection())

	selectors := []string{"one", "-two", "one"}
	pkg.SetComponentSelectors(selectors)
	selectors[0] = "changed-input"
	snapshot, applied := pkg.ComponentSelectors()
	require.True(t, applied)
	require.True(t, pkg.HasComponentSelection())
	require.Equal(t, []string{"one", "-two", "one"}, snapshot)
	snapshot[1] = "changed-output"
	actual, _ := pkg.ComponentSelectors()
	require.Equal(t, []string{"one", "-two", "one"}, actual)

	pkgCopy := pkg
	pkgCopy.SetComponentSelectors(nil)
	empty, applied := pkgCopy.ComponentSelectors()
	require.True(t, applied)
	require.True(t, pkgCopy.HasComponentSelection())
	require.Empty(t, empty)
	actual, _ = pkg.ComponentSelectors()
	require.Equal(t, []string{"one", "-two", "one"}, actual)
}

func TestPackageRemoveImages(t *testing.T) {
	t.Parallel()

	pkg := api.Package{
		Components: []api.Component{
			{
				Images:        []api.Image{{Name: "registry.example/app:1.0.0"}},
				ImageArchives: []api.ImageArchive{{Path: "images.tar"}},
				Charts:        []api.Chart{{Name: "chart"}},
			},
			{
				Images:       []api.Image{{Name: "registry.example/other:1.0.0"}},
				Repositories: []api.Repository{{URL: "https://example.com/repo.git"}},
			},
		},
	}

	pkg.RemoveImages()

	require.Nil(t, pkg.Components[0].Images)
	require.Nil(t, pkg.Components[0].ImageArchives)
	require.Len(t, pkg.Components[0].Charts, 1)
	require.Nil(t, pkg.Components[1].Images)
	require.Len(t, pkg.Components[1].Repositories, 1)
}

func TestPackageRemoveRepositories(t *testing.T) {
	t.Parallel()

	pkg := api.Package{
		Components: []api.Component{
			{
				Repositories: []api.Repository{{URL: "https://example.com/repo.git"}},
				Charts:       []api.Chart{{Name: "chart"}},
			},
			{
				Repositories: []api.Repository{{URL: "https://example.com/other.git"}},
				Images:       []api.Image{{Name: "registry.example/app:1.0.0"}},
			},
		},
	}

	pkg.RemoveRepositories()

	require.Nil(t, pkg.Components[0].Repositories)
	require.Len(t, pkg.Components[0].Charts, 1)
	require.Nil(t, pkg.Components[1].Repositories)
	require.Len(t, pkg.Components[1].Images, 1)
}

func TestPackageOverrideNamespace(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		pkg       api.Package
		namespace string
		wantErr   string
		assert    func(t *testing.T, pkg api.Package)
	}{
		{
			name:    "rejects when preventNamespaceOverride is true",
			pkg:     api.Package{Metadata: api.PackageMetadata{PreventNamespaceOverride: true}},
			wantErr: "package explicitly prevents namespace overrides",
		},
		{
			name:    "rejects init config",
			pkg:     api.Package{Kind: api.ZarfInitConfig},
			wantErr: "package kind is not a ZarfPackageConfig, cannot override namespace",
		},
		{
			name: "rejects multiple unique namespaces",
			pkg: api.Package{
				Components: []api.Component{{
					Charts:    []api.Chart{{Namespace: "ns-a"}},
					Manifests: []api.Manifest{{Namespace: "ns-b"}},
				}},
			},
			wantErr: "package contains 2 unique namespaces, cannot override namespace",
		},
		{
			name: "overrides empty namespace when no charts or manifests exist",
			pkg: api.Package{
				Components: []api.Component{{
					Actions: api.ComponentActions{
						OnDeploy: api.ActionSet{
							Before: []api.Action{
								{Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Namespace: ""}}},
								{Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Namespace: "other"}}},
							},
						},
					},
				}},
			},
			namespace: "target",
			assert: func(t *testing.T, pkg api.Package) {
				t.Helper()
				actions := pkg.Components[0].Actions.OnDeploy.Before
				require.Equal(t, "target", actions[0].Wait.Cluster.Namespace)
				require.Equal(t, "other", actions[1].Wait.Cluster.Namespace)
			},
		},
		{
			name: "overrides matching single namespace across charts, manifests, and action waits",
			pkg: api.Package{
				Components: []api.Component{
					{
						Charts:    []api.Chart{{Namespace: "old"}},
						Manifests: []api.Manifest{{Namespace: "old"}},
					},
					{
						Actions: api.ComponentActions{
							OnCreate: api.ActionSet{
								Before: []api.Action{{Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Namespace: "old"}}}},
							},
							OnDeploy: api.ActionSet{
								After:     []api.Action{{Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Namespace: "keep"}}}},
								OnSuccess: []api.Action{{Wait: &api.ActionWait{}}},
							},
							OnRemove: api.ActionSet{
								OnFailure: []api.Action{{Wait: nil}},
							},
						},
					},
				},
			},
			namespace: "new",
			assert: func(t *testing.T, pkg api.Package) {
				t.Helper()
				require.Equal(t, "new", pkg.Components[0].Charts[0].Namespace)
				require.Equal(t, "new", pkg.Components[0].Manifests[0].Namespace)
				require.Equal(t, "new", pkg.Components[1].Actions.OnCreate.Before[0].Wait.Cluster.Namespace)
				require.Equal(t, "keep", pkg.Components[1].Actions.OnDeploy.After[0].Wait.Cluster.Namespace)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pkg := tt.pkg
			err := pkg.OverrideNamespace(tt.namespace)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			if tt.assert != nil {
				tt.assert(t, pkg)
			}
		})
	}
}
