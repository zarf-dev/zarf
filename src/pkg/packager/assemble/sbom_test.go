// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package assemble

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/anchore/syft/syft/format/syftjson/model"
	"github.com/anchore/syft/syft/pkg"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	clayout "github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestCreateImageSBOM(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	outputPath := t.TempDir()
	img := empty.Image
	err := createImageSBOM(ctx, t.TempDir(), outputPath, img, "docker.io/foo/bar:latest")
	require.NoError(t, err)

	fileContent, err := os.ReadFile(filepath.Join(outputPath, "docker.io_foo_bar_latest.json"))
	require.NoError(t, err)
	require.NotEmpty(t, fileContent)
	betaOutputPath := t.TempDir()
	err = createImageSBOMResource(ctx, t.TempDir(), betaOutputPath, img, "nginx", "docker.io/library/nginx:latest")
	require.NoError(t, err)
	betaSBOM, err := os.ReadFile(filepath.Join(betaOutputPath, filepath.FromSlash(layout.ImageSBOMResourcePath("nginx"))))
	require.NoError(t, err)
	require.NotEmpty(t, betaSBOM)
	var betaDoc model.Document
	require.NoError(t, json.Unmarshal(betaSBOM, &betaDoc))
	require.Equal(t, "docker.io/library/nginx", betaDoc.Source.Name)
	require.Contains(t, string(betaSBOM), "docker.io/library/nginx:latest")
}

func TestCreateImageSBOMNonExistentCachePath(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	outputPath := t.TempDir()
	// Cache path that doesn't exist yet
	cachePath := filepath.Join(t.TempDir(), "non-existent-cache")
	img := empty.Image
	err := createImageSBOM(ctx, cachePath, outputPath, img, "docker.io/foo/bar:latest")
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(outputPath, "docker.io_foo_bar_latest.json"))
}

func TestCreateImageSBOMPreservesCache(t *testing.T) {
	t.Parallel()

	for _, outputError := range []bool{false, true} {
		name := "success"
		if outputError {
			name = "output error"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cachePath := t.TempDir()
			imageCachePath := filepath.Join(cachePath, layout.ImagesDir)
			require.NoError(t, os.MkdirAll(imageCachePath, 0o700))
			cachedPath := filepath.Join(imageCachePath, "existing-layer")
			cachedContent := []byte("shared cache content")
			require.NoError(t, os.WriteFile(cachedPath, cachedContent, 0o600))

			layer := layerFromFiles(t, map[string]string{"example.txt": "image content"})
			img, err := mutate.AppendLayers(empty.Image, layer)
			require.NoError(t, err)
			sbomPath := filepath.Join(t.TempDir(), "sbom.json")
			if outputError {
				require.NoError(t, os.Mkdir(sbomPath, 0o700))
			}

			err = createImageSBOMAtPath(testutil.TestContext(t), cachePath, sbomPath, img, "docker.io/foo/bar:latest")
			if outputError {
				var pathErr *os.PathError
				require.ErrorAs(t, err, &pathErr)
				require.Equal(t, sbomPath, pathErr.Path)
			} else {
				require.NoError(t, err)
			}
			actual, err := os.ReadFile(cachedPath)
			require.NoError(t, err)
			require.Equal(t, cachedContent, actual)
		})
	}
}

func TestSBOMImageIdentifiers(t *testing.T) {
	t.Parallel()

	canonical, err := transform.ParseImageRef("nginx")
	require.NoError(t, err)

	t.Run("uses declared beta aliases", func(t *testing.T) {
		identifiers, err := sbomImageIdentifiers(canonical, true, map[string][]string{
			canonical.Reference: {"nginx", "docker.io/library/nginx:latest"},
		})
		require.NoError(t, err)
		require.Equal(t, []string{"nginx", "docker.io/library/nginx:latest"}, identifiers)
	})
	t.Run("uses canonical alpha reference", func(t *testing.T) {
		identifiers, err := sbomImageIdentifiers(canonical, false, nil)
		require.NoError(t, err)
		require.Equal(t, []string{"docker.io/library/nginx:latest"}, identifiers)
	})
	t.Run("rejects missing beta declarations", func(t *testing.T) {
		_, err := sbomImageIdentifiers(canonical, true, nil)
		require.EqualError(t, err, `no declared references found for image "docker.io/library/nginx:latest"`)
	})
}

func TestAddDeclaredSBOMImageReference(t *testing.T) {
	t.Parallel()

	canonical, err := transform.ParseImageRef("nginx")
	require.NoError(t, err)
	declaredReferences := map[string][]string{}
	addDeclaredSBOMImageReference(declaredReferences, "nginx", canonical)
	addDeclaredSBOMImageReference(declaredReferences, "docker.io/library/nginx:latest", canonical)
	addDeclaredSBOMImageReference(declaredReferences, "nginx", canonical)
	require.Equal(t, map[string][]string{
		canonical.Reference: {"nginx", "docker.io/library/nginx:latest"},
	}, declaredReferences)
}

func TestImageSBOMTargetsExpandDeclaredAliases(t *testing.T) {
	t.Parallel()

	canonical, err := transform.ParseImageRef("nginx")
	require.NoError(t, err)
	buildPath := t.TempDir()
	imageLayout, err := clayout.Write(filepath.Join(buildPath, string(layout.ImagesDir)), empty.Index)
	require.NoError(t, err)
	require.NoError(t, imageLayout.AppendImage(empty.Image, clayout.WithAnnotations(map[string]string{
		ocispec.AnnotationRefName: canonical.Reference,
	})))

	targets, err := imageSBOMTargets(buildPath, []images.PulledImage{{Image: canonical}}, true, map[string][]string{
		canonical.Reference: {"nginx", "docker.io/library/nginx:latest"},
	})
	require.NoError(t, err)
	require.Len(t, targets, 2)
	require.Equal(t, "nginx", targets[0].resourceIdentifier)
	require.Equal(t, "docker.io/library/nginx:latest", targets[1].resourceIdentifier)
	require.Equal(t, canonical.Reference, targets[0].imageReference)
	require.Equal(t, canonical.Reference, targets[1].imageReference)
}

// findArtifact looks a package up by name in a syft document. Decoding into
// syft's own model rather than a local projection means a change to the
// syft-json shape surfaces here, which is the point: the document is a zarf
// output, so its schema is part of what these tests are guarding.
func findArtifact(doc model.Document, name string) (version string, pkgType pkg.Type, ok bool) {
	for _, a := range doc.Artifacts {
		if a.Name == name {
			return a.Version, a.Type, true
		}
	}
	return "", "", false
}

func layerFromFiles(t *testing.T, files map[string]string) v1.Layer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}))
		_, err := tw.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
	})
	require.NoError(t, err)
	return layer
}

func TestCreateImageSBOMContents(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	apkInstalledDB := `P:musl
V:1.2.4-r2
A:aarch64
T:the musl c library
L:MIT

P:zlib
V:1.3-r2
A:aarch64
T:A compression library
L:Zlib
`
	layer := layerFromFiles(t, map[string]string{
		"lib/apk/db/installed": apkInstalledDB,
	})
	img, err := mutate.AppendLayers(empty.Image, layer)
	require.NoError(t, err)

	outputPath := t.TempDir()
	err = createImageSBOM(ctx, t.TempDir(), outputPath, img, "docker.io/foo/bar:latest")
	require.NoError(t, err)

	b, err := os.ReadFile(filepath.Join(outputPath, "docker.io_foo_bar_latest.json"))
	require.NoError(t, err)
	var doc model.Document
	require.NoError(t, json.Unmarshal(b, &doc))

	version, pkgType, ok := findArtifact(doc, "musl")
	require.True(t, ok, "expected musl package in image SBOM artifacts")
	require.Equal(t, "1.2.4-r2", version)
	require.Equal(t, pkg.ApkPkg, pkgType)

	version, _, ok = findArtifact(doc, "zlib")
	require.True(t, ok, "expected zlib package in image SBOM artifacts")
	require.Equal(t, "1.3-r2", version)

	require.Equal(t, "zarf", doc.Descriptor.Name)
	require.NotEmpty(t, doc.Source.Type)
	require.NotEmpty(t, doc.Schema.URL)
	require.NotEmpty(t, doc.ArtifactRelationships)
}

func TestCreateFileSBOMContents(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	component := v1alpha1.ZarfComponent{
		Name: "test-component",
		Files: []v1alpha1.ZarfFile{
			{Target: "requirements.txt"},
		},
	}

	// Lay out the component tar the way assemble produces it:
	// <component>/files/<idx>/<basename(target)>
	buildPath := t.TempDir()
	componentsDir := filepath.Join(buildPath, string(layout.ComponentsDir))
	require.NoError(t, os.MkdirAll(componentsDir, 0o755))

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	// tar entry names are always slash-separated, so filepath.Join would emit
	// backslashes on Windows and the extractor would reject the entry.
	entry := path.Join(component.Name, string(layout.FilesComponentDir), filepath.ToSlash(layout.ComponentFileRelPath(0, "requirements.txt")))
	content := "flask==2.0.1\nrequests==2.31.0\n"
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: entry, Mode: 0o644, Size: int64(len(content))}))
	_, err := tw.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(componentsDir, component.Name+".tar"), buf.Bytes(), 0o644))

	outputPath := t.TempDir()
	err = createFileSBOM(ctx, convert.PackageFromV1alpha1(v1alpha1.ZarfPackage{Components: []v1alpha1.ZarfComponent{component}}).Components[0], outputPath, buildPath)
	require.NoError(t, err)

	b, err := os.ReadFile(filepath.Join(outputPath, "zarf-component-test-component.json"))
	require.NoError(t, err)
	var doc model.Document
	require.NoError(t, json.Unmarshal(b, &doc))

	version, pkgType, ok := findArtifact(doc, "flask")
	require.True(t, ok, "expected flask package in file SBOM artifacts")
	require.Equal(t, "2.0.1", version)
	require.Equal(t, pkg.PythonPkg, pkgType)

	_, _, ok = findArtifact(doc, "requests")
	require.True(t, ok, "expected requests package in file SBOM artifacts")

	require.Equal(t, "zarf", doc.Descriptor.Name)
	require.NotEmpty(t, doc.ArtifactRelationships)

	betaOutputPath := t.TempDir()
	err = createFileSBOMResource(ctx, convert.PackageFromV1alpha1(v1alpha1.ZarfPackage{Components: []v1alpha1.ZarfComponent{component}}).Components[0], betaOutputPath, buildPath)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(betaOutputPath, filepath.FromSlash(layout.ComponentSBOMResourcePath("test-component"))))
}
