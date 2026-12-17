// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package component

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	goyaml "github.com/goccy/go-yaml"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/errdef"
	registryremote "github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/pkg/archive"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	"github.com/zarf-dev/zarf/src/pkg/packager/assemble"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/packager/load"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2/registry"
)

func defaultTestRemoteOptions() types.RemoteOptions {
	return types.RemoteOptions{PlainHTTP: true}
}

func localComponentResourceSet(componentPath string) *load.ResourceSet {
	return load.NewResourceSet(filepath.Dir(componentPath))
}

func createRegistry(ctx context.Context, t *testing.T) ref.Namespace {
	t.Helper()
	return testutil.OCINamespace(t, testutil.SetupInMemoryRegistryDynamic(ctx, t), "my-namespace")
}

func TestPublishComponentAndAssembleRepeatedRemoteImportResources(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	componentDir := t.TempDir()
	for relativePath, contents := range map[string]string{
		"values.yaml":                    "enabled: true\n",
		"schema.json":                    `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`,
		"chart/Chart.yaml":               "apiVersion: v2\nname: test\nversion: 0.1.0\n",
		"chart/templates/configmap.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: chart\n",
		"chart-values.yaml":              "replicas: 1\n",
		"manifest.yaml":                  "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: manifest\n",
		"kustomize/kustomization.yaml":   "resources:\n  - resource.yaml\n",
		"kustomize/resource.yaml":        "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: kustomize\n",
		"file.txt":                       "file\n",
	} {
		resourcePath := filepath.Join(componentDir, relativePath)
		require.NoError(t, os.MkdirAll(filepath.Dir(resourcePath), 0o700))
		require.NoError(t, os.WriteFile(resourcePath, []byte(contents), 0o600))
	}
	component := v1beta1.ComponentConfig{
		APIVersion: v1beta1.APIVersion,
		Kind:       v1beta1.ZarfComponentConfig,
		Metadata:   v1beta1.ComponentMetadata{Name: "all-resources", Version: "0.0.1"},
		Values:     v1beta1.Values{Files: []string{"values.yaml"}, Schema: "schema.json"},
		Component: v1beta1.ComponentSpec{
			Charts:    []v1beta1.Chart{{Name: "test", Namespace: "default", Local: &v1beta1.LocalSource{Path: "chart"}, ValuesFiles: []v1beta1.ValuesFile{{Path: "chart-values.yaml"}}}},
			Manifests: []v1beta1.Manifest{{Name: "manifest", Files: []string{"manifest.yaml"}}, {Name: "kustomize", Kustomize: v1beta1.KustomizeManifest{Files: []string{"kustomize"}}}},
			Files:     []v1beta1.File{{Source: "file.txt", Destination: "/tmp/file.txt"}},
		},
	}
	componentYAML, err := goyaml.Marshal(component)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(componentDir, "base.yaml"), componentYAML, 0o600))
	component.Component = v1beta1.ComponentSpec{
		Import: v1beta1.ComponentImport{Local: []v1beta1.ComponentImportLocal{{Path: "base.yaml"}}},
		Charts: []v1beta1.Chart{{Name: "test", Namespace: "overridden", ReleaseName: "custom-release"}},
	}
	component.Values = v1beta1.Values{}
	componentYAML, err = goyaml.Marshal(component)
	require.NoError(t, err)
	componentPath := filepath.Join(componentDir, "component.yaml")
	require.NoError(t, os.WriteFile(componentPath, componentYAML, 0o600))

	published, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	packageDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(packageDir, "nested"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(packageDir, "nested", "indirect.yaml"), []byte(fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: indirect
component:
  import:
    remote:
      - url: oci://%s
`, published.Reference.String())), 0o600))
	packageYAML := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: remote-component-import
components:
  - name: imported-indirectly
    import:
      local:
        - path: nested/indirect.yaml
  - name: imported
    import:
      remote:
        - url: oci://%s
  - name: imported-again
    import:
      remote:
        - url: oci://%s
`, published.Reference.String(), published.Reference.String())
	require.NoError(t, os.WriteFile(filepath.Join(packageDir, layout.ZarfYAML), []byte(packageYAML), 0o600))
	cachePath := t.TempDir()
	loaded, err := load.Package(ctx, packageDir, load.PackageOptions{DefinitionOptions: load.DefinitionOptions{CachePath: cachePath, RemoteOptions: defaultTestRemoteOptions()}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, loaded.Close()) })
	resourcePath, err := loaded.Resources.Path(convert.PackageToV1alpha1(loaded.Definition).Components[0].Files[0].Source)
	require.NoError(t, err)

	pkgLayout, err := assemble.AssemblePackage(ctx, loaded, assemble.AssembleOptions{CachePath: cachePath, SkipSBOM: true, RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkgLayout.Cleanup()) })
	require.Equal(t, "overridden", pkgLayout.Definition().Components[0].Charts[0].Namespace)
	require.Equal(t, "custom-release", pkgLayout.Definition().Components[0].Charts[0].ReleaseName)
	require.NoFileExists(t, resourcePath)

	for _, componentName := range []string{"imported", "imported-again", "imported-indirectly"} {
		assembledComponentDir := t.TempDir()
		chartsDir, err := pkgLayout.GetComponentDir(ctx, assembledComponentDir, componentName, layout.ChartsComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(chartsDir, "test.tgz"))

		valuesDir, err := pkgLayout.GetComponentDir(ctx, assembledComponentDir, componentName, layout.ValuesComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(valuesDir, "test-0"))

		filesDir, err := pkgLayout.GetComponentDir(ctx, assembledComponentDir, componentName, layout.FilesComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(filesDir, "0", "file.txt"))

		manifestsDir, err := pkgLayout.GetComponentDir(ctx, assembledComponentDir, componentName, layout.ManifestsComponentDir)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(manifestsDir, "manifest-0.yaml"))
		require.FileExists(t, filepath.Join(manifestsDir, "kustomization-kustomize-0.yaml"))
	}
}

func TestPublishComponentChartRevisionOverrides(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	base := v1beta1.ComponentConfig{
		APIVersion: v1beta1.APIVersion, Kind: v1beta1.ZarfComponentConfig,
		Metadata: v1beta1.ComponentMetadata{Name: "base"},
		Component: v1beta1.ComponentSpec{Charts: []v1beta1.Chart{
			{Name: "helm", Namespace: "default", HelmRepository: &v1beta1.HelmRepositorySource{
				Name: "upstream", URL: "https://example.com/charts", Version: "1.0.0",
			}},
			{Name: "git", Namespace: "default", Git: &v1beta1.GitSource{
				URL: "https://example.com/charts.git", Path: "charts/app", Ref: v1beta1.GitRef{Tag: "v1"},
			}},
			{Name: "oci", Namespace: "default", OCI: &v1beta1.OCISource{
				URL: "oci://example.com/chart", Ref: v1beta1.OCIRef{Tag: "v1"},
			}},
		}},
	}
	writeConfig := func(path string, config v1beta1.ComponentConfig) {
		t.Helper()
		b, err := goyaml.Marshal(config)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, b, 0o600))
	}
	writeConfig(filepath.Join(dir, "base.yaml"), base)
	parent := v1beta1.ComponentConfig{
		APIVersion: v1beta1.APIVersion, Kind: v1beta1.ZarfComponentConfig,
		Metadata: v1beta1.ComponentMetadata{Name: "revisions", Version: "1.0.0"},
		Component: v1beta1.ComponentSpec{
			Import: v1beta1.ComponentImport{Local: []v1beta1.ComponentImportLocal{{Path: "base.yaml"}}},
			Charts: []v1beta1.Chart{
				{Name: "helm", HelmRepository: &v1beta1.HelmRepositorySource{Version: "2.0.0"}},
				{Name: "git", Git: &v1beta1.GitSource{Ref: v1beta1.GitRef{Branch: "release"}}},
				{Name: "oci", OCI: &v1beta1.OCISource{Ref: v1beta1.OCIRef{Tag: "v2"}}},
			},
		},
	}
	path := filepath.Join(dir, "component.yaml")
	writeConfig(path, parent)
	published, err := PublishToRegistry(ctx, path, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)
	config, _ := getPublishedComponent(ctx, t, published.Reference)
	base.Component.Charts[0].HelmRepository.Version = "2.0.0"
	base.Component.Charts[1].Git.Ref = v1beta1.GitRef{Branch: "release"}
	base.Component.Charts[2].OCI.Ref = v1beta1.OCIRef{Tag: "v2"}
	require.Equal(t, base.Component.Charts, config.Component.Charts)

	parent.Component.Charts[0].HelmRepository.URL = "https://example.com/other-charts"
	writeConfig(path, parent)
	_, err = PublishToRegistry(ctx, path, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.ErrorContains(t, err, "cannot override helmRepository.url")

	parent.Component.Charts[0].HelmRepository.URL = ""
	parent.Component.Charts[0].OCI = &v1beta1.OCISource{URL: "oci://example.com/chart", Ref: v1beta1.OCIRef{Tag: "v2"}}
	writeConfig(path, parent)
	_, err = PublishToRegistry(ctx, path, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.ErrorContains(t, err, `chart "helm" must include exactly one source`)
}

func TestPublishComponent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	published, err := PublishToRegistry(ctx, filepath.Join("testdata", "publish-component-v1beta1", "component.yaml"), createRegistry(ctx, t), PublishOptions{
		SignManifestOptions: nil,
		RemoteOptions:       defaultTestRemoteOptions(),
	})
	require.NoError(t, err)

	component, manifest := getPublishedComponent(ctx, t, published.Reference)
	require.Equal(t, layout.ZarfComponentConfigMediaType, manifest.Config.MediaType)
	require.NotEmpty(t, manifest.Layers)
	require.Equal(t, []string{"resources/0/component-values.yaml"}, component.Values.Files)
	require.Equal(t, "resources/1/component-values.schema.json", component.Values.Schema)
	require.Equal(t, "resources/2/local-chart", component.Component.Charts[0].Local.Path)
	require.Equal(t, "resources/3/local-chart-values.yaml", component.Component.Charts[0].ValuesFiles[0].Path)
	require.Equal(t, "https://example.com/remote-chart-values.yaml", component.Component.Charts[0].ValuesFiles[1].Path)
	require.Equal(t, "resources/4/local-manifest.yaml", component.Component.Manifests[0].Files[0])
	require.Equal(t, "https://example.com/remote-manifest.yaml", component.Component.Manifests[1].Files[0])
	require.Equal(t, "resources/5/local-file.txt", component.Component.Files[0].Source)
	require.Equal(t, "https://example.com/remote-file.txt", component.Component.Files[1].Source)

	layerTitles := make([]string, 0, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		layerTitles = append(layerTitles, layer.Annotations[ocispec.AnnotationTitle])
		require.Equal(t, layer.Annotations[ocispec.AnnotationTitle], layer.Annotations[layout.ComponentResourceMountPathAnnotation])
	}
	for _, localPath := range []string{
		"resources/0/component-values.yaml",
		"resources/1/component-values.schema.json",
		"resources/2/local-chart/Chart.yaml",
		"resources/2/local-chart/templates/configmap.yaml",
		"resources/3/local-chart-values.yaml",
		"resources/4/local-manifest.yaml",
		"resources/5/local-file.txt",
	} {
		require.Contains(t, layerTitles, localPath)
	}
	for _, remotePath := range []string{
		"https://example.com/remote-chart-values.yaml",
		"https://example.com/remote-file.txt",
		"https://example.com/remote-manifest.yaml",
	} {
		require.NotContains(t, layerTitles, remotePath)
	}
}

func TestPublishComponentRequiresChartNamespace(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "publish-component-v1beta1"))))
	componentPath := filepath.Join(dir, "component.yaml")
	component, err := load.ComponentConfig(componentPath)
	require.NoError(t, err)
	component.Component.Charts[0].Namespace = ""
	b, err := goyaml.Marshal(component)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(componentPath, b, 0o600))

	ctx := t.Context()
	_, err = load.ComponentDefinition(ctx, componentPath, load.ComponentOptions{})
	require.ErrorContains(t, err, `chart "local-chart" must include a namespace`)
	_, err = PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.ErrorContains(t, err, `chart "local-chart" must include a namespace`)
}

func TestPublishComponentSignsManifest(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	signOpts := signing.DefaultSignManifestOptions()
	signOpts.Key = filepath.Join("..", "signing", "testdata", "cosign.key")
	signOpts.Password = "test"
	published, err := PublishToRegistry(ctx, filepath.Join("testdata", "publish-component-v1beta1", "component.yaml"), createRegistry(ctx, t), PublishOptions{
		SignManifestOptions: &signOpts,
		RemoteOptions:       defaultTestRemoteOptions(),
	})
	require.NoError(t, err)

	verifyOpts := signing.DefaultVerifyManifestOptions()
	verifyOpts.Key = filepath.Join("..", "signing", "testdata", "cosign.pub")
	require.NoError(t, signing.VerifyManifest(ctx, published.Reference.String(), verifyOpts, defaultTestRemoteOptions()))
}

func TestPublishComponentDoesNotTagOnSigningFailure(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	componentPath := filepath.Join("testdata", "publish-component-v1beta1", "component.yaml")
	destination := createRegistry(ctx, t)
	signOpts := signing.DefaultSignManifestOptions()
	signOpts.Key = filepath.Join(t.TempDir(), "missing.key")

	_, err := PublishToRegistry(ctx, componentPath, destination, PublishOptions{
		SignManifestOptions: &signOpts,
		RemoteOptions:       defaultTestRemoteOptions(),
	})
	require.Error(t, err)

	config, err := load.ComponentConfig(componentPath)
	require.NoError(t, err)
	componentRef, err := componentReference(destination, config)
	require.NoError(t, err)
	remote, err := zoci.NewRemote(ctx, componentRef, ocispec.Platform{}, zoci.RemoteClientOptions{
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.NoError(t, err)
	_, err = remote.Repo().Resolve(ctx, componentRef.Tag())
	require.ErrorIs(t, err, errdef.ErrNotFound)
}

func TestPublishComponentFlavor(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	published, err := PublishToRegistry(ctx, filepath.Join("testdata", "publish-component-v1beta1", "component-flavor.yaml"), createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)
	require.Equal(t, "0.0.1-test", published.Reference.Tag())

	component, _ := getPublishedComponent(ctx, t, published.Reference)
	require.Equal(t, "test", component.Variant.Flavor)
}

func TestPublishComponentRejectsNegativeRetries(t *testing.T) {
	t.Parallel()

	_, err := PublishToRegistry(context.Background(), filepath.Join("testdata", "publish-component-v1beta1", "component.yaml"), createRegistry(context.Background(), t), PublishOptions{
		Retries:       -1,
		RemoteOptions: defaultTestRemoteOptions(),
	})
	require.EqualError(t, err, "component publish failed: retries cannot be negative")
}

func TestLegacyPublishComponentIgnoresDestinationSelector(t *testing.T) {
	t.Parallel()

	destination := registry.Reference{
		Registry:   testutil.SetupInMemoryRegistryDynamic(t.Context(), t),
		Repository: "team",
		Reference:  "ignored",
	}
	componentPath := filepath.Join("testdata", "publish-component-v1beta1", "component-flavor.yaml")
	ref, err := Publish(t.Context(), componentPath, destination, PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)
	require.Equal(t, "team/published-component", ref.Repository)
	require.Equal(t, "0.0.1-test", ref.Reference)
}

func TestPublishComponentResolvesRemoteImportsFromLocalConfig(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	destination := createRegistry(ctx, t)
	remoteComponentPath := filepath.Join(root, "remote-component.yaml")
	require.NoError(t, os.WriteFile(filepath.Join(root, "remote-file.txt"), []byte("remote file"), 0o600))
	require.NoError(t, os.WriteFile(remoteComponentPath, []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: remote-component
  version: 0.0.1
component:
  files:
    - source: remote-file.txt
      destination: /tmp/remote-file.txt
`), 0o600))
	remote, err := PublishToRegistry(ctx, remoteComponentPath, destination, PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	childDir := filepath.Join(root, "child")
	require.NoError(t, os.Mkdir(childDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(childDir, "component.yaml"), []byte(fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: local-import
  version: 0.0.1
component:
  import:
    remote:
      - url: oci://%s
`, remote.Reference.String())), 0o600))
	componentPath := filepath.Join(root, "component.yaml")
	require.NoError(t, os.WriteFile(componentPath, []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: publishing-component
  version: 0.0.1
component:
  import:
    local:
      - path: child/component.yaml
`), 0o600))

	published, err := PublishToRegistry(ctx, componentPath, destination, PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	component, manifest := getPublishedComponent(ctx, t, published.Reference)
	require.Empty(t, component.Component.Import)
	require.Equal(t, []v1beta1.File{{Source: "resources/0/remote-file.txt", Destination: "/tmp/remote-file.txt"}}, component.Component.Files)
	require.Len(t, manifest.Layers, 1)
	require.Equal(t, "resources/0/remote-file.txt", manifest.Layers[0].Annotations[ocispec.AnnotationTitle])
}

func TestPublishComponentImageArchivesUseOCILayout(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "images.tar")
	imageLayout := filepath.Join("..", "images", "testdata", "oras-oci-layout", "images")
	require.NoError(t, archive.Compress(ctx, []string{imageLayout}, archivePath, archive.CompressOpts{}))
	componentPath := filepath.Join(t.TempDir(), "component.yaml")
	componentYAML := []byte(fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: image-archive-component
  version: 0.0.1
component:
  imageArchives:
    - path: %q
      images:
        - name: ghcr.io/zarf-dev/images/hello-world:latest
          id: hello
`, archivePath))
	require.NoError(t, os.WriteFile(componentPath, componentYAML, 0o600))

	published, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	component, manifest := getPublishedComponent(ctx, t, published.Reference)
	require.Equal(t, "images", component.Component.ImageArchives[0].Path)
	require.Equal(t, "hello", component.Component.ImageArchives[0].Images[0].ID)
	packagePath := filepath.Join(t.TempDir(), "zarf.yaml")
	packageYAML := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: archive-import
components:
  - name: app
    import:
      remote:
        - url: oci://%s
`, published.Reference.String())
	require.NoError(t, os.WriteFile(packagePath, []byte(packageYAML), 0o600))
	resolved, err := load.PackageDefinition(ctx, packagePath, load.DefinitionOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)
	image, err := convert.PackageToV1beta1(resolved).Components[0].GetImageByID("hello")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/zarf-dev/images/hello-world:latest", image.Reference)

	layerTitles := make([]string, 0, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		layerTitles = append(layerTitles, layer.Annotations[ocispec.AnnotationTitle])
	}
	require.Contains(t, layerTitles, "images/oci-layout")
	require.Contains(t, layerTitles, "images/index.json")
	require.NotContains(t, layerTitles, "images.tar")
	require.Contains(t, layerTitles, "images/blobs/sha256/03b62250a3cb1abd125271d393fc08bf0cc713391eda6b57c02d1ef85efcc25c")
}

func TestPublishComponentResolvesLocalImports(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	childDir := filepath.Join(root, "child")
	require.NoError(t, os.Mkdir(childDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(childDir, "child-file.txt"), []byte("child file"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(childDir, "child-values.yaml"), []byte("child: value"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "root-values.yaml"), []byte("root: value"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(childDir, "component.yaml"), []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: imported-component
  version: 0.0.1
values:
  files:
    - child-values.yaml
component:
  files:
    - source: child-file.txt
      destination: /tmp/child-file.txt
`), 0o600))
	componentPath := filepath.Join(root, "component.yaml")
	require.NoError(t, os.WriteFile(componentPath, []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: importing-component
  version: 0.0.1
values:
  files:
    - root-values.yaml
component:
  import:
    local:
      - path: child/component.yaml
`), 0o600))

	published, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	component, manifest := getPublishedComponent(ctx, t, published.Reference)
	require.Empty(t, component.Component.Import)
	require.Equal(t, []string{"resources/0/child-values.yaml", "resources/1/root-values.yaml"}, component.Values.Files)
	require.Equal(t, []v1beta1.File{{Source: "resources/2/child-file.txt", Destination: "/tmp/child-file.txt"}}, component.Component.Files)

	layerTitles := make([]string, 0, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		layerTitles = append(layerTitles, layer.Annotations[ocispec.AnnotationTitle])
	}
	require.Contains(t, layerTitles, "resources/0/child-values.yaml")
	require.Contains(t, layerTitles, "resources/1/root-values.yaml")
	require.Contains(t, layerTitles, "resources/2/child-file.txt")
	require.NotContains(t, layerTitles, "child/component.yaml")
}

func TestPublishComponentMergesNestedImportedValuesSchemasFromRelativePath(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root, err := os.MkdirTemp(".", "schema-import-*")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	childDir := filepath.Join(root, "child")
	grandchildDir := filepath.Join(childDir, "grandchild")
	require.NoError(t, os.MkdirAll(grandchildDir, 0o700))

	writeConfig := func(path, contents string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	}
	writeConfig(filepath.Join(grandchildDir, "schema.json"), `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "nested": {
      "type": "string",
      "minLength": 3
    }
  }
}`)
	writeConfig(filepath.Join(grandchildDir, "component.yaml"), `apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: grandchild
  version: 0.0.1
values:
  schema: schema.json
component: {}
`)
	writeConfig(filepath.Join(childDir, "schema.json"), `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "child": {
      "type": "boolean"
    }
  }
}`)
	writeConfig(filepath.Join(childDir, "component.yaml"), `apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: child
  version: 0.0.1
values:
  schema: schema.json
component:
  import:
    local:
      - path: grandchild/component.yaml
`)
	componentPath := filepath.Join(root, "component.yaml")
	writeConfig(componentPath, `apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: root
  version: 0.0.1
component:
  import:
    local:
      - path: child/component.yaml
`)

	published, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	packageDir := t.TempDir()
	writeConfig(filepath.Join(packageDir, layout.ZarfYAML), fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: schema-import
components:
  - name: imported
    import:
      remote:
        - url: oci://%s
`, published.Reference.String()))
	loaded, err := load.Package(ctx, packageDir, load.PackageOptions{DefinitionOptions: load.DefinitionOptions{
		CachePath:     t.TempDir(),
		RemoteOptions: defaultTestRemoteOptions(),
	}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, loaded.Close()) })

	properties, ok := loaded.ValuesSchema["properties"].(map[string]any)
	require.True(t, ok)
	nested, ok := properties["nested"].(map[string]any)
	require.True(t, ok)
	require.InDelta(t, float64(3), nested["minLength"], 0)
	require.NoError(t, value.Values{"nested": "abc"}.ValidateAgainstSchema(ctx, loaded.ValuesSchema, "remote component schema", value.ValidateOptions{}))
	require.Error(t, value.Values{"nested": "no"}.ValidateAgainstSchema(ctx, loaded.ValuesSchema, "remote component schema", value.ValidateOptions{}))
}

func TestPublishComponentSelectsImportsForComponentArchitecture(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	for architecture := range map[string]struct{}{"amd64": {}, "arm64": {}} {
		componentYAML := []byte(fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: %s-component
  version: 0.0.1
variant:
  architecture: %s
component:
  images:
    - name: example.com/%s:latest
`, architecture, architecture, architecture))
		require.NoError(t, os.WriteFile(filepath.Join(root, architecture+".yaml"), componentYAML, 0o600))
	}
	componentPath := filepath.Join(root, "component.yaml")
	require.NoError(t, os.WriteFile(componentPath, []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: architecture-component
  version: 0.0.1
variant:
  architecture: arm64
component:
  import:
    local:
      - path: amd64.yaml
      - path: arm64.yaml
`), 0o600))

	published, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	component, _ := getPublishedComponentForArchitecture(ctx, t, published.Reference, "arm64")
	require.Equal(t, "arm64", component.Variant.Architecture)
	require.Equal(t, []v1beta1.Image{{Name: "example.com/arm64:latest"}}, component.Component.Images)
}

func TestPublishComponentArchitectureIndexImportsMatchingFlavorVariant(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	destination := createRegistry(ctx, t)
	const flavor = "hardened"

	signOpts := signing.DefaultSignManifestOptions()
	signOpts.Key = filepath.Join("..", "signing", "testdata", "cosign.key")
	signOpts.Password = "test"

	for _, architecture := range []string{"amd64", "arm64"} {
		componentPath := filepath.Join(root, architecture+".yaml")
		require.NoError(t, os.WriteFile(filepath.Join(root, architecture+".txt"), []byte(architecture), 0o600))
		componentYAML := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: architecture-variant
  version: 0.0.1
variant:
  flavor: %s
  architecture: %s
component:
  files:
    - source: %s.txt
      destination: /tmp/variant.txt
`, flavor, architecture, architecture)
		require.NoError(t, os.WriteFile(componentPath, []byte(componentYAML), 0o600))
		published, err := PublishToRegistry(ctx, componentPath, destination, PublishOptions{
			SignManifestOptions: &signOpts,
			RemoteOptions:       defaultTestRemoteOptions(),
		})
		require.NoError(t, err)
		require.Equal(t, "0.0.1-hardened", published.Reference.Tag())
	}

	published, err := ref.Parse(fmt.Sprintf("%s/architecture-variant:0.0.1-%s", destination, flavor))
	require.NoError(t, err)
	repo, err := registryremote.NewRepository(published.Registry() + "/" + published.Repository())
	require.NoError(t, err)
	repo.Registry.PlainHTTP = true
	rootDescriptor, err := repo.Resolve(ctx, published.Tag())
	require.NoError(t, err)
	require.Equal(t, ocispec.MediaTypeImageIndex, rootDescriptor.MediaType)

	verifyOpts := signing.DefaultVerifyManifestOptions()
	verifyOpts.Key = filepath.Join("..", "signing", "testdata", "cosign.pub")
	require.NoError(t, signing.VerifyManifest(ctx, published.String(), verifyOpts, defaultTestRemoteOptions()))

	packagePath := filepath.Join(root, "zarf.yaml")
	packageYAML := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: architecture-import
  architecture: arm64
components:
  - name: imported
    import:
      remote:
        - url: oci://%s
`, published.String())
	require.NoError(t, os.WriteFile(packagePath, []byte(packageYAML), 0o600))
	loaded, err := load.Package(ctx, root, load.PackageOptions{DefinitionOptions: load.DefinitionOptions{
		CachePath:     t.TempDir(),
		Flavor:        flavor,
		RemoteOptions: defaultTestRemoteOptions(),
	}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, loaded.Close()) })

	contents, err := loaded.Resources.ReadFile(convert.PackageToV1beta1(loaded.Definition).Components[0].Files[0].Source)
	require.NoError(t, err)
	require.Equal(t, "arm64", string(contents))
}

func TestPublishComponentRejectsGenericAndArchitectureSpecificReferenceMixing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	destination := createRegistry(ctx, t)
	writeComponent := func(t *testing.T, filename, architecture string) string {
		t.Helper()
		componentPath := filepath.Join(root, filename)
		variant := ""
		if architecture != "" {
			variant = "variant:\n  architecture: " + architecture + "\n"
		}
		componentYAML := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: mixed-variant
  version: 0.0.1
%scomponent: {}
`, variant)
		require.NoError(t, os.WriteFile(componentPath, []byte(componentYAML), 0o600))
		return componentPath
	}

	generic := writeComponent(t, "generic.yaml", "")
	arm64 := writeComponent(t, "arm64.yaml", "arm64")
	_, err := PublishToRegistry(ctx, generic, destination, PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)
	_, err = PublishToRegistry(ctx, arm64, destination, PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.ErrorContains(t, err, "architecture-generic artifact")
}

func TestPublishComponentNormalizesExternalResources(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	componentDir := filepath.Join(root, "component")
	externalDir := filepath.Join(root, "external")
	require.NoError(t, os.MkdirAll(componentDir, 0o700))
	for relativePath := range map[string]string{
		"values.yaml":                  "values: true",
		"schema.json":                  `{}`,
		"chart/Chart.yaml":             "apiVersion: v2\nname: test\nversion: 0.1.0",
		"chart-values.yaml":            "chart: true",
		"manifest.yaml":                "apiVersion: v1\nkind: ConfigMap",
		"kustomize/kustomization.yaml": "resources: []",
		"file.txt":                     "file",
	} {
		path := filepath.Join(externalDir, relativePath)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("resource"), 0o600))
	}
	component := v1beta1.ComponentConfig{
		APIVersion: "zarf.dev/v1beta1",
		Kind:       "ZarfComponentConfig",
		Metadata:   v1beta1.ComponentMetadata{Name: "external-resources", Version: "0.0.1"},
		Values:     v1beta1.Values{Files: []string{"../external/values.yaml"}, Schema: filepath.Join(externalDir, "schema.json")},
		Component: v1beta1.ComponentSpec{
			Charts: []v1beta1.Chart{{
				Name:        "test",
				Namespace:   "default",
				Local:       &v1beta1.LocalSource{Path: filepath.Join(externalDir, "chart")},
				ValuesFiles: []v1beta1.ValuesFile{{Path: "../external/chart-values.yaml"}},
			}},
			Manifests: []v1beta1.Manifest{{
				Name:      "test",
				Files:     []string{filepath.Join(externalDir, "manifest.yaml")},
				Kustomize: v1beta1.KustomizeManifest{Files: []string{"../external/kustomize"}},
			}},
			Files: []v1beta1.File{{Source: filepath.Join(externalDir, "file.txt"), Destination: "/tmp/file.txt"}},
		},
	}
	componentYAML, err := goyaml.Marshal(component)
	require.NoError(t, err)
	componentPath := filepath.Join(componentDir, "component.yaml")
	require.NoError(t, os.WriteFile(componentPath, componentYAML, 0o600))

	published, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.NoError(t, err)

	publishedComponent, manifest := getPublishedComponent(ctx, t, published.Reference)
	require.Equal(t, "resources/0/values.yaml", publishedComponent.Values.Files[0])
	require.Equal(t, "resources/1/schema.json", publishedComponent.Values.Schema)
	require.Equal(t, "resources/2/chart", publishedComponent.Component.Charts[0].Local.Path)
	require.Equal(t, "resources/3/chart-values.yaml", publishedComponent.Component.Charts[0].ValuesFiles[0].Path)
	require.Equal(t, "resources/4/manifest.yaml", publishedComponent.Component.Manifests[0].Files[0])
	require.Equal(t, "resources/5/kustomize", publishedComponent.Component.Manifests[0].Kustomize.Files[0])
	require.Equal(t, "resources/6/file.txt", publishedComponent.Component.Files[0].Source)

	layerMounts := make([]string, 0, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		layerMounts = append(layerMounts, layer.Annotations[layout.ComponentResourceMountPathAnnotation])
	}
	for _, mountPath := range []string{
		"resources/0/values.yaml",
		"resources/1/schema.json",
		"resources/2/chart/Chart.yaml",
		"resources/3/chart-values.yaml",
		"resources/4/manifest.yaml",
		"resources/5/kustomize/kustomization.yaml",
		"resources/6/file.txt",
	} {
		require.Contains(t, layerMounts, mountPath)
	}
}

func TestPublishComponentRejectsOnCreateActions(t *testing.T) {
	t.Parallel()

	componentPath := filepath.Join(t.TempDir(), "component.yaml")
	componentYAML := []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: on-create-component
  version: 0.0.1
component:
  actions:
    onCreate:
      before:
        - cmd: echo prepare
`)
	require.NoError(t, os.WriteFile(componentPath, componentYAML, 0o600))

	_, err := PublishToRegistry(context.Background(), componentPath, createRegistry(context.Background(), t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.EqualError(t, err, "onCreate actions are not supported for published remote components")
}

func TestPublishComponentRejectsAllowAnyDirectory(t *testing.T) {
	t.Parallel()

	componentPath := filepath.Join(t.TempDir(), "component.yaml")
	componentYAML := []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: unrestricted
  version: 0.0.1
component:
  manifests:
    - name: app
      kustomize:
        files:
          - kustomize
        allowAnyDirectory: true
`)
	require.NoError(t, os.WriteFile(componentPath, componentYAML, 0o600))

	ctx := context.Background()
	_, err := PublishToRegistry(ctx, componentPath, createRegistry(ctx, t), PublishOptions{RemoteOptions: defaultTestRemoteOptions()})
	require.ErrorContains(t, err, `manifest "app" uses kustomize.allowAnyDirectory`)
}

func getPublishedComponent(ctx context.Context, t *testing.T, published ref.Reference) (v1beta1.ComponentConfig, ocispec.Manifest) {
	return getPublishedComponentForArchitecture(ctx, t, published, "")
}

func getPublishedComponentForArchitecture(ctx context.Context, t *testing.T, published ref.Reference, architecture string) (v1beta1.ComponentConfig, ocispec.Manifest) {
	t.Helper()

	repo, err := registryremote.NewRepository(published.Registry() + "/" + published.Repository())
	require.NoError(t, err)
	repo.Registry.PlainHTTP = true
	descriptor, err := repo.Resolve(ctx, published.Tag())
	require.NoError(t, err)
	if descriptor.MediaType == ocispec.MediaTypeImageIndex {
		descriptor, err = oras.Resolve(ctx, repo, published.Tag(), oras.ResolveOptions{TargetPlatform: &ocispec.Platform{Architecture: architecture}})
		require.NoError(t, err)
	}
	require.Equal(t, ocispec.MediaTypeImageManifest, descriptor.MediaType)
	require.NotZero(t, descriptor.Size)

	manifestReader, err := repo.Manifests().Fetch(ctx, descriptor)
	require.NoError(t, err)
	manifestBytes, err := io.ReadAll(manifestReader)
	require.NoError(t, err)
	require.NoError(t, manifestReader.Close())
	var manifest ocispec.Manifest
	require.NoError(t, json.Unmarshal(manifestBytes, &manifest))

	componentReader, err := repo.Blobs().Fetch(ctx, manifest.Config)
	require.NoError(t, err)
	componentBytes, err := io.ReadAll(componentReader)
	require.NoError(t, err)
	require.NoError(t, componentReader.Close())
	var component v1beta1.ComponentConfig
	require.NoError(t, json.Unmarshal(componentBytes, &component))
	return component, manifest
}

func TestComponentResourcesRejectUnsupportedRemoteSources(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		component v1beta1.ComponentConfig
		wantErr   string
	}{
		{
			name: "values file",
			component: v1beta1.ComponentConfig{
				Values: v1beta1.Values{Files: []string{"https://example.com/values.yaml"}},
			},
			wantErr: `resource "https://example.com/values.yaml" must be local`,
		},
		{
			name: "values schema",
			component: v1beta1.ComponentConfig{
				Values: v1beta1.Values{Schema: "https://example.com/values.schema.json"},
			},
			wantErr: `resource "https://example.com/values.schema.json" must be local`,
		},
		{
			name: "local chart",
			component: v1beta1.ComponentConfig{
				Component: v1beta1.ComponentSpec{Charts: []v1beta1.Chart{{Local: &v1beta1.LocalSource{Path: "https://example.com/chart.tgz"}}}},
			},
			wantErr: `resource "https://example.com/chart.tgz" must be local`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			componentPath := filepath.Join(t.TempDir(), "component.yaml")
			_, _, err := normalizeComponentResources(tt.component, nil, localComponentResourceSet(componentPath))
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestComponentResourcesAllowsSupportedRemoteSources(t *testing.T) {
	t.Parallel()

	component := v1beta1.ComponentConfig{
		Component: v1beta1.ComponentSpec{
			Charts: []v1beta1.Chart{{ValuesFiles: []v1beta1.ValuesFile{{Path: "https://example.com/chart-values.yaml"}}}},
			Manifests: []v1beta1.Manifest{{
				Files:     []string{"https://example.com/manifest.yaml"},
				Kustomize: v1beta1.KustomizeManifest{Files: []string{"https://example.com/kustomization.yaml"}},
			}},
			Files: []v1beta1.File{{Source: "https://example.com/file.txt"}},
		},
	}
	componentPath := filepath.Join(t.TempDir(), "component.yaml")
	_, resources, err := normalizeComponentResources(component, nil, localComponentResourceSet(componentPath))
	require.NoError(t, err)
	require.Empty(t, resources.resources)
}
