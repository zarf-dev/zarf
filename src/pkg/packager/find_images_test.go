// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/goccy/go-yaml"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8syaml "sigs.k8s.io/yaml"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

func TestFindImagesDiscoversIndexSignaturesAndAttestations(t *testing.T) {
	ctx := testutil.TestContext(t)
	const username, password = "registry-user", "registry-password"
	address := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
	dockerConfig := t.TempDir()
	encodedAuth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	config := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, address, encodedAuth)
	require.NoError(t, os.WriteFile(filepath.Join(dockerConfig, "config.json"), []byte(config), 0o600))
	t.Setenv("DOCKER_CONFIG", dockerConfig)

	repository := address + "/example"
	repo, err := remote.NewRepository(repository)
	require.NoError(t, err)
	repo.Registry.Client, err = oci.NewAuthClientFromDocker(ctx, true, 0, nil)
	require.NoError(t, err)
	manifest := testutil.PushSinglePlatformImage(ctx, t, repo, "amd64")
	manifest.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	index := testutil.PushIndex(ctx, t, repo, []ocispec.Descriptor{manifest})
	require.NoError(t, repo.Tag(ctx, index, "v1"))
	prefix := "sha256-" + index.Digest.Encoded()
	for _, suffix := range []string{"sig", "att", "sbom"} {
		require.NoError(t, repo.Tag(ctx, manifest, prefix+"."+suffix))
	}

	packagePath := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(packagePath, "zarf.yaml"), []byte(`kind: ZarfPackageConfig
metadata:
  name: scan
components:
  - name: app
    manifests:
      - name: app
        files:
          - pod.yaml
`), 0o600))
	pod := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: app
spec:
  containers:
    - name: app
      image: %s:v1
`, repository)
	require.NoError(t, os.WriteFile(filepath.Join(packagePath, "pod.yaml"), []byte(pod), 0o600))

	scans, err := FindImages(ctx, packagePath, FindImagesOptions{
		CachePath:     t.TempDir(),
		RemoteOptions: types.RemoteOptions{InsecureSkipTLSVerify: true},
	})
	require.NoError(t, err)
	require.Len(t, scans, 1)
	require.ElementsMatch(t, []ImageMatch{
		{Image: api.Image{Name: repository + ":v1"}, MatchType: MatchDefinite},
		{Image: api.Image{Name: repository + ":" + prefix + ".sig"}, MatchType: MatchCosign},
		{Image: api.Image{Name: repository + ":" + prefix + ".att"}, MatchType: MatchCosign},
	}, scans[0].Matches)
}

func TestFindImages(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	tests := []struct {
		name           string
		packagePath    string
		opts           FindImagesOptions
		expectedErr    string
		expectedImages []ComponentImageScan
	}{
		{
			name:        "agent deployment",
			packagePath: "./testdata/find-images/agent",
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "ghcr.io/zarf-dev/zarf/agent:v0.38.1"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "ghcr.io/zarf-dev/zarf/agent:sha256-f8b1c2f99349516ae1bd0711a19697abcc41555076b0ae90f1a70ca6b50dcbd8.sig"}, MatchType: MatchCosign},
					},
				},
			},
		},
		{
			name:        "helm chart excludes test resources by default",
			packagePath: "./testdata/find-images/helm-chart",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "docker.io/library/nginx:1.16.0"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "docker.io/library/alpine:latest"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "kustomization",
			packagePath: "./testdata/find-images/kustomize",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "ghcr.io/zarf-dev/zarf/agent:v0.38.1"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "valid-image-uri",
			packagePath: "./testdata/find-images/valid-image-uri",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "10.0.0.1:443/zarf-dev/zarf/agent:v0.38.1"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "docker.io/library/alpine:latest"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "docker.io/library/foo_bar:latest"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "foo.com:8080/bar:1.2.3"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "ghcr.io/zarf-dev/zarf/agent:v0.38.1"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "registry.io/foo/project--id.module--name.ver---sion--name:latest"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "xn--7o8h.com/myimage:9.8.7"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "image not found",
			packagePath: "./testdata/find-images/agent",
			opts: FindImagesOptions{
				Why:        "foobar",
				SkipCosign: true,
			},
			expectedErr: "image foobar not found in any charts or manifests",
		},
		{
			name:        "invalid helm repository",
			packagePath: "./testdata/find-images/invalid-helm-repo",
			opts: FindImagesOptions{
				RepoHelmChartPath: "test",
				SkipCosign:        true,
			},
			expectedErr: "cannot convert the Git repository https://github.com/zarf-dev/zarf-public-test.git to a Helm chart without a version tag",
		},
		{
			name:        "validate repo Helm Chart ",
			packagePath: "./testdata/find-images/repo-chart-path",
			opts: FindImagesOptions{
				RepoHelmChartPath:   "charts/podinfo",
				KubeVersionOverride: "1.24.0-0",
				SkipCosign:          true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "docker.io/curlimages/curl:7.69.0"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "docker.io/giantswarm/tiny-tools:latest"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "docker.io/stefanprodan/grpc_health_probe:v0.3.0"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "ghcr.io/stefanprodan/podinfo:6.4.0"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "invalid manifest yaml",
			packagePath: "./testdata/find-images/invalid-manifest-yaml",
			opts: FindImagesOptions{
				SkipCosign: true,
				Why:        "foobar",
			},
			expectedErr: "failed to unmarshal manifest: error converting YAML to JSON: yaml: line 12: could not find expected ':'",
		},
		{
			name:        "ocirepo",
			packagePath: "./testdata/find-images/flux-oci-repo",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "ghcr.io/stefanprodan/manifests/podinfo:6.4.1"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "ghcr.io/stefanprodan/manifests/podinfo@sha256:fc60d367cc05bedae04d6030e270daa89c3d82fa18b1a155314102b2fca39652"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "fuzzy",
			packagePath: "./testdata/find-images/fuzzy",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "quay.io/cephcsi/cephcsi:v3.14.1"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "quay.io/csiaddons/k8s-sidecar:v0.12.0"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "registry.k8s.io/sig-storage/csi-attacher:v4.8.1"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "registry.k8s.io/sig-storage/csi-node-driver-registrar:v2.13.0"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "registry.k8s.io/sig-storage/csi-provisioner:v5.2.0"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "registry.k8s.io/sig-storage/csi-resizer:v1.13.2"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "registry.k8s.io/sig-storage/csi-snapshotter:v8.2.1"}, MatchType: MatchPossible},
					},
				},
				{
					ComponentName: "underscores",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "docker.io/percona/mongodb_exporter:0.47.1"}, MatchType: MatchPossible},
						{Image: api.Image{Name: "docker.io/library/alpine:3.23"}, MatchType: MatchPossible},
					},
				},
			},
		},
		{
			name:        "values from package definition",
			packagePath: "./testdata/find-images/values",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "docker.io/library/nginx:1.25.0"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "values from options",
			packagePath: "./testdata/find-images/values-options",
			opts: FindImagesOptions{
				SkipCosign: true,
				Values: value.Values{
					"config": map[string]any{
						"tag": "1.24.0",
					},
				},
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "docker.io/library/nginx:1.24.0"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "values from options override package definition",
			packagePath: "./testdata/find-images/values",
			opts: FindImagesOptions{
				SkipCosign: true,
				Values: value.Values{
					"config": map[string]any{
						"tag": "2.0.0",
					},
				},
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "docker.io/library/nginx:2.0.0"}, MatchType: MatchDefinite},
					},
				},
			},
		},
		{
			name:        "pod volume image",
			packagePath: "./testdata/find-images/pod-volume-image",
			opts: FindImagesOptions{
				SkipCosign: true,
			},
			expectedImages: []ComponentImageScan{
				{
					ComponentName: "baseline",
					Matches: []ImageMatch{
						{Image: api.Image{Name: "ghcr.io/zarf-dev/zarf/agent:v0.68.1"}, MatchType: MatchDefinite},
						{Image: api.Image{Name: "quay.io/almalinuxorg/10-minimal:10"}, MatchType: MatchDefinite},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			imagesScans, err := FindImages(ctx, tt.packagePath, tt.opts)
			if tt.expectedErr != "" {
				require.EqualError(t, err, tt.expectedErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, tt.expectedImages, len(imagesScans))
			for i, expected := range tt.expectedImages {
				require.Equal(t, expected.ComponentName, imagesScans[i].ComponentName)
				require.ElementsMatch(t, expected.Matches, imagesScans[i].Matches)
				require.ElementsMatch(t, expected.WhyResources, imagesScans[i].WhyResources)
			}
		})
	}
}

func TestFindImagesFromRepositoryHelmChartWithBranchRef(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	repoURL := createRepositoryHelmChart(t)
	packageDir := t.TempDir()
	packageDefinition := fmt.Sprintf(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: repository-chart
components:
  - name: baseline
    repositories:
      - url: %s
        ref:
          branch: main
`, repoURL)
	require.NoError(t, os.WriteFile(filepath.Join(packageDir, "zarf.yaml"), []byte(packageDefinition), 0o600))

	images, err := FindImages(ctx, packageDir, FindImagesOptions{
		RepoHelmChartPath: "/",
		SkipCosign:        true,
	})
	require.NoError(t, err)
	require.Equal(t, []ComponentImageScan{{
		ComponentName: "baseline",
		Matches: []ImageMatch{
			{Image: api.Image{Name: "docker.io/library/nginx:1.25.0"}, MatchType: MatchDefinite},
		},
	}}, images)
}

func createRepositoryHelmChart(t *testing.T) string {
	t.Helper()

	repositoryDir := t.TempDir()
	repository, err := git.PlainInitWithOptions(repositoryDir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.Main},
	})
	require.NoError(t, err)

	require.NoError(t, os.MkdirAll(filepath.Join(repositoryDir, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(repositoryDir, "Chart.yaml"), []byte("apiVersion: v2\nname: repository-chart\nversion: 0.1.0\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repositoryDir, "templates", "deployment.yaml"), []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: repository-chart
spec:
  selector:
    matchLabels:
      app: repository-chart
  template:
    metadata:
      labels:
        app: repository-chart
    spec:
      containers:
        - name: app
          image: nginx:1.25.0
`), 0o600))

	worktree, err := repository.Worktree()
	require.NoError(t, err)
	require.NoError(t, worktree.AddGlob("."))
	_, err = worktree.Commit("add chart", &git.CommitOptions{Author: &object.Signature{
		Name:  "Zarf Test",
		Email: "zarf@example.com",
		When:  time.Unix(0, 0),
	}})
	require.NoError(t, err)

	return (&url.URL{
		Scheme: "file",
		Path:   "/" + strings.TrimPrefix(filepath.ToSlash(repositoryDir), "/"),
	}).String()
}

func TestFindDefinitionImages(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)

	tests := []struct {
		name                           string
		packagePath                    string
		expectedErr                    string
		expectedDefinitionImageResults []DefinitionImageResult
	}{
		{
			name:        "no image archives",
			packagePath: "./testdata/find-images/helm-chart/",
			expectedDefinitionImageResults: []DefinitionImageResult{
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "baseline",
						Matches: []ImageMatch{
							{Image: api.Image{Name: "docker.io/library/alpine:latest"}, MatchType: MatchDefinite},
							{Image: api.Image{Name: "docker.io/library/nginx:1.16.0"}, MatchType: MatchDefinite},
						},
					},
				},
			},
		},
		{
			name:        "images found in archives",
			packagePath: "./testdata/find-images/image-archives/",
			expectedDefinitionImageResults: []DefinitionImageResult{
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "manifest-referencing-image-in-archive",
					},
				},
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "manifest-referencing-image-not-in-archive",
						Matches: []ImageMatch{
							{Image: api.Image{Name: "docker.io/library/alpine:latest"}, MatchType: MatchDefinite},
						},
					},
				},
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "image-archive-component",
					},
					ImageArchives: []api.ImageArchive{
						{
							Images: []api.ArchiveImage{{Name: "docker.io/library/scratch:latest"}},
						},
					},
				},
			},
		},
		{
			name:        "images found in different archives",
			packagePath: "./testdata/find-images/multiple-image-archives/",
			expectedDefinitionImageResults: []DefinitionImageResult{
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "manifest-referencing-image-in-archive",
					},
				},
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "manifest-referencing-scratch-other-image-in-archive",
					},
				},
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "manifest-referencing-image-not-in-archive",
						Matches: []ImageMatch{
							{Image: api.Image{Name: "docker.io/library/alpine:latest"}, MatchType: MatchDefinite},
						},
					},
				},
				{
					ComponentImageScan: ComponentImageScan{
						ComponentName: "image-archive-component",
					},
					ImageArchives: []api.ImageArchive{
						{
							Images: []api.ArchiveImage{{Name: "docker.io/library/scratch:latest"}},
						},
						{
							Images: []api.ArchiveImage{{Name: "docker.io/library/scratch:other"}},
						},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := FindImagesOptions{SkipCosign: true}
			definitionImageResults, err := FindDefinitionImages(ctx, tt.packagePath, opts)

			if tt.expectedErr != "" {
				require.EqualError(t, err, tt.expectedErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, tt.expectedDefinitionImageResults, len(definitionImageResults))

			for i, expected := range tt.expectedDefinitionImageResults {
				require.Equal(t, expected.ComponentName, definitionImageResults[i].ComponentName)
				require.ElementsMatch(t, expected.Matches, definitionImageResults[i].Matches)
				for j, expectedArchive := range expected.ImageArchives {
					require.ElementsMatch(t, expectedArchive.Images, definitionImageResults[i].ImageArchives[j].Images)
				}
			}
		})
	}
}

func TestFindDefinitionImagesComponentConfig(t *testing.T) {
	t.Parallel()
	ctx := testutil.TestContext(t)
	dir := t.TempDir()
	image := "docker.io/library/nginx:1.27"
	pod := corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "app"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: "app", Image: image},
		}},
	}
	manifest, err := k8syaml.Marshal(pod)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pod.yaml"), manifest, 0o600))
	config := v1beta1.ComponentConfig{
		APIVersion: v1beta1.APIVersion,
		Kind:       v1beta1.ZarfComponentConfig,
		Metadata:   v1beta1.ComponentMetadata{Name: "app"},
		Component: v1beta1.ComponentSpec{
			Images: []v1beta1.Image{{Name: "nginx:1.27", ID: "web"}},
			Manifests: []v1beta1.Manifest{
				{Name: "app", Files: []string{"pod.yaml"}},
			},
		},
	}
	configBytes, err := yaml.Marshal(config)
	require.NoError(t, err)
	configPath := filepath.Join(dir, "app.yaml")
	require.NoError(t, os.WriteFile(configPath, configBytes, 0o600))
	results, err := FindDefinitionImages(ctx, configPath, FindImagesOptions{SkipCosign: true})
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, config.Metadata.Name, results[0].ComponentName)
	require.Equal(t, []ImageMatch{
		{Image: api.Image{Name: "nginx:1.27", ID: "web"}, MatchType: MatchDefinite},
	}, results[0].Matches)
}

func TestFindImagesWhyExcludesHelmTestResources(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	packagePath := "./testdata/find-images/helm-chart"

	_, err := FindImages(ctx, packagePath, FindImagesOptions{Why: "busybox", SkipCosign: true})
	require.EqualError(t, err, "image busybox not found in any charts or manifests")
}

func TestBuildImageMap(t *testing.T) {
	t.Parallel()

	podSpec := corev1.PodSpec{
		InitContainers: []corev1.Container{
			{
				Image: "init-image",
			},
			{
				Image: "duplicate-image",
			},
		},
		Containers: []corev1.Container{
			{
				Image: "container-image",
			},
			{
				Image: "alpine:latest",
			},
		},
		EphemeralContainers: []corev1.EphemeralContainer{
			{
				EphemeralContainerCommon: corev1.EphemeralContainerCommon{
					Image: "ephemeral-image",
				},
			},
			{
				EphemeralContainerCommon: corev1.EphemeralContainerCommon{
					Image: "duplicate-image",
				},
			},
		},
	}
	imgMap := appendToImageMap(map[string]bool{}, podSpec)
	expectedImgMap := map[string]bool{
		"init-image":      true,
		"duplicate-image": true,
		"container-image": true,
		"alpine:latest":   true,
		"ephemeral-image": true,
	}
	require.Equal(t, expectedImgMap, imgMap)
}

func TestGetSortedImages(t *testing.T) {
	t.Parallel()

	matchedImages := map[string]bool{
		"C": true,
		"A": true,
		"E": true,
		"D": true,
	}
	maybeImages := map[string]bool{
		"Z": true,
		"A": true,
		"B": true,
	}
	sortedMatchedImages, sortedMaybeImages := getSortedImages(matchedImages, maybeImages)
	expectedSortedMatchedImages := []string{"A", "C", "D", "E"}
	require.Equal(t, expectedSortedMatchedImages, sortedMatchedImages)
	expectedSortedMaybeImages := []string{"B", "Z"}
	require.Equal(t, expectedSortedMaybeImages, sortedMaybeImages)
}
