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

	versions := api.KnownAPIVersions()
	require.Equal(t, []string{v1alpha1.APIVersion, v1beta1.APIVersion}, versions)
	require.NotEmpty(t, versions[0])
	require.NotEmpty(t, versions[1])
}

func TestPackageIsSBOMAble(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pkg  api.Package
		want bool
	}{
		{
			name: "returns false without components",
		},
		{
			name: "returns false for charts, manifests and repositories only",
			pkg: api.Package{Components: []api.Component{{
				Charts:       []api.Chart{{Name: "chart"}},
				Manifests:    []api.Manifest{{Name: "manifest"}},
				Repositories: []api.Repository{{URL: "https://example.com/repo.git"}},
			}}},
		},
		{
			name: "finds images",
			pkg:  api.Package{Components: []api.Component{{Images: []api.Image{{Name: "registry.example/app:1.0.0"}}}}},
			want: true,
		},
		{
			name: "finds image archives",
			pkg:  api.Package{Components: []api.Component{{ImageArchives: []api.ImageArchive{{Path: "images.tar"}}}}},
			want: true,
		},
		{
			name: "finds files",
			pkg:  api.Package{Components: []api.Component{{Files: []api.File{{Source: "file.txt"}}}}},
			want: true,
		},
		{
			name: "finds data injections",
			pkg:  api.Package{Components: []api.Component{{DataInjections: []api.ZarfDataInjection{{}}}}},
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
		pkg  api.Package
		want bool
	}{
		{name: "init config", pkg: api.Package{Kind: api.ZarfInitConfig}, want: true},
		{name: "package config", pkg: api.Package{Kind: api.ZarfPackageConfig}},
		{name: "omitted kind"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.pkg.IsInitConfig())
		})
	}
}

func TestComponentGetImagesEmpty(t *testing.T) {
	t.Parallel()

	images := api.Component{}.GetImages()
	require.NotNil(t, images)
	require.Empty(t, images)
}

func TestPackageRemoveImages(t *testing.T) {
	t.Parallel()

	pkg := api.Package{Components: []api.Component{
		{
			Charts:        []api.Chart{{Name: "chart"}},
			Repositories:  []api.Repository{{URL: "https://example.com/first.git"}},
			Images:        []api.Image{{Name: "registry.example/first:1.0.0"}},
			ImageArchives: []api.ImageArchive{{Path: "first.tar"}},
		},
		{
			Charts:       []api.Chart{{Name: "other"}},
			Repositories: []api.Repository{{URL: "https://example.com/second.git"}},
			Images:       []api.Image{{Name: "registry.example/second:1.0.0"}},
		},
	}}

	pkg.RemoveImages()

	for _, component := range pkg.Components {
		require.Nil(t, component.Images)
		require.Nil(t, component.ImageArchives)
	}
	require.Len(t, pkg.Components[0].Charts, 1)
	require.Len(t, pkg.Components[0].Repositories, 1)
	require.Len(t, pkg.Components[1].Charts, 1)
	require.Len(t, pkg.Components[1].Repositories, 1)
}

func TestPackageRemoveRepositories(t *testing.T) {
	t.Parallel()

	pkg := api.Package{Components: []api.Component{
		{
			Charts:       []api.Chart{{Name: "chart"}},
			Repositories: []api.Repository{{URL: "https://example.com/first.git"}},
			Images:       []api.Image{{Name: "registry.example/first:1.0.0"}},
		},
		{
			Repositories: []api.Repository{{URL: "https://example.com/second.git"}},
			Images:       []api.Image{{Name: "registry.example/second:1.0.0"}},
		},
	}}

	pkg.RemoveRepositories()

	for _, component := range pkg.Components {
		require.Nil(t, component.Repositories)
	}
	require.Len(t, pkg.Components[0].Charts, 1)
	require.Len(t, pkg.Components[0].Images, 1)
	require.Len(t, pkg.Components[1].Images, 1)
}

func TestPackageOverrideNamespace(t *testing.T) {
	t.Parallel()

	t.Run("refuses when the package prevents overrides", func(t *testing.T) {
		t.Parallel()

		pkg := api.Package{
			Kind:     api.ZarfPackageConfig,
			Metadata: api.PackageMetadata{PreventNamespaceOverride: true},
		}
		require.ErrorContains(t, pkg.OverrideNamespace("target"), "prevents namespace overrides")
	})

	t.Run("refuses for an init package", func(t *testing.T) {
		t.Parallel()

		pkg := api.Package{Kind: api.ZarfInitConfig}
		require.ErrorContains(t, pkg.OverrideNamespace("target"), "cannot override namespace")
	})

	t.Run("refuses multiple unique namespaces", func(t *testing.T) {
		t.Parallel()

		pkg := api.Package{
			Kind: api.ZarfPackageConfig,
			Components: []api.Component{
				{Charts: []api.Chart{{Name: "first", Namespace: "first"}}},
				{Manifests: []api.Manifest{{Name: "second", Namespace: "second"}}},
			},
		}
		require.ErrorContains(t, pkg.OverrideNamespace("target"), "2 unique namespaces")
	})

	t.Run("overrides empty action namespaces when no chart or manifest sets one", func(t *testing.T) {
		t.Parallel()

		pkg := api.Package{
			Kind: api.ZarfPackageConfig,
			Components: []api.Component{{
				Actions: api.ComponentActions{OnDeploy: api.ActionSet{
					Before: []api.Action{{
						Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Kind: "Pod", Name: "pod"}},
					}},
				}},
			}},
		}

		require.NoError(t, pkg.OverrideNamespace("target"))
		clusterWait := pkg.Components[0].Actions.OnDeploy.Before[0].Wait.Cluster
		require.Equal(t, "target", clusterWait.Namespace)
	})

	t.Run("propagates the single namespace and leaves the rest alone", func(t *testing.T) {
		t.Parallel()

		pkg := api.Package{
			Kind: api.ZarfPackageConfig,
			Components: []api.Component{{
				Charts: []api.Chart{
					{Name: "matching", Namespace: "original"},
					{Name: "second", Namespace: "original"},
				},
				Manifests: []api.Manifest{
					{Name: "matching", Namespace: "original"},
				},
				Actions: api.ComponentActions{OnCreate: api.ActionSet{
					Before: []api.Action{
						{Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Kind: "Pod", Name: "matching", Namespace: "original"}}},
						{Wait: &api.ActionWait{Cluster: &api.ActionWaitCluster{Kind: "Pod", Name: "other", Namespace: "unrelated"}}},
						{Cmd: "no wait"},
					},
				}},
			}},
		}

		require.NoError(t, pkg.OverrideNamespace("target"))

		component := pkg.Components[0]
		require.Equal(t, "target", component.Charts[0].Namespace)
		require.Equal(t, "target", component.Charts[1].Namespace)
		require.Equal(t, "target", component.Manifests[0].Namespace)
		require.Equal(t, "target", component.Actions.OnCreate.Before[0].Wait.Cluster.Namespace)
		require.Equal(t, "unrelated", component.Actions.OnCreate.Before[1].Wait.Cluster.Namespace)
		require.Nil(t, component.Actions.OnCreate.Before[2].Wait)
	})
}

func TestPackageComponentSelectorsDefault(t *testing.T) {
	t.Parallel()

	pkg := api.Package{}
	selectors, applied := pkg.ComponentSelectors()
	require.Empty(t, selectors)
	require.False(t, applied)
}
