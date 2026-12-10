// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package layout

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	"oras.land/oras-go/v2/errdef"
)

func TestAnnotationsFromMetadata(t *testing.T) {
	t.Parallel()

	pkg := api.Package{Metadata: api.PackageMetadata{
		Name:          "foo",
		Description:   "bar",
		URL:           "https://field.example.com",
		Authors:       "Field Author",
		Documentation: "field-documentation",
		Source:        "field-source",
		Vendor:        "field-vendor",
		Annotations: map[string]string{
			"url":                            "https://annotation.example.com",
			"authors":                        "Annotation Author",
			"documentation":                  "annotation-documentation",
			"source":                         "annotation-source",
			"vendor":                         "annotation-vendor",
			"metadata.url":                   "https://custom.example.com",
			"org.opencontainers.image.title": "overridden",
			"org.opencontainers.image.new":   "new-field",
		},
	}}
	annotations := AnnotationsFromMetadata(pkg)
	expectedAnnotations := map[string]string{
		"org.opencontainers.image.title":         "overridden",
		"org.opencontainers.image.description":   "bar",
		"org.opencontainers.image.url":           "https://field.example.com",
		"org.opencontainers.image.authors":       "Field Author",
		"org.opencontainers.image.documentation": "field-documentation",
		"org.opencontainers.image.source":        "field-source",
		"org.opencontainers.image.vendor":        "field-vendor",
		"org.opencontainers.image.new":           "new-field",
		"metadata.url":                           "https://custom.example.com",
		"url":                                    "https://annotation.example.com",
		"authors":                                "Annotation Author",
		"documentation":                          "annotation-documentation",
		"source":                                 "annotation-source",
		"vendor":                                 "annotation-vendor",
	}
	require.Equal(t, expectedAnnotations, annotations)
}

func TestAnnotationsFromMetadata_PreservesV1alpha1Precedence(t *testing.T) {
	t.Parallel()

	pkg := convert.PackageFromV1alpha1(v1alpha1.ZarfPackage{
		Metadata: v1alpha1.ZarfMetadata{
			Name:        "foo",
			Description: "bar",
			URL:         "https://legacy.example.com",
			Annotations: map[string]string{
				"metadata.url":        "https://custom.example.com",
				ocispec.AnnotationURL: "https://override.example.com",
			},
		},
	})

	require.Equal(t, map[string]string{
		ocispec.AnnotationTitle:       "foo",
		ocispec.AnnotationDescription: "bar",
		ocispec.AnnotationURL:         "https://override.example.com",
		"metadata.url":                "https://custom.example.com",
	}, AnnotationsFromMetadata(pkg))
}

func TestResourceAnnotations(t *testing.T) {
	t.Parallel()

	pkg := api.Package{APIVersion: v1beta1.APIVersion}
	attachmentPath := AttachmentsDir + "/README.md"
	require.Equal(t, map[string]string{
		ocispec.AnnotationTitle: attachmentPath,
		ResourceKindAnnotation:  ResourceKindAttachment,
	}, resourceAnnotations(attachmentPath, pkg))

	sbomPath := ComponentSBOMResourcePath("metrics")
	require.Equal(t, map[string]string{
		ocispec.AnnotationTitle: sbomPath,
		ResourceKindAnnotation:  ResourceKindSBOM,
	}, resourceAnnotations(sbomPath, pkg))

	imageSBOMPath := ImageSBOMResourcePath("longhornio/longhorn-ui:v1.11.2")
	require.Equal(t, map[string]string{
		ocispec.AnnotationTitle: imageSBOMPath,
		ResourceKindAnnotation:  ResourceKindSBOM,
	}, resourceAnnotations(imageSBOMPath, pkg))
}

func TestComputeManifestAnnotatesV1Beta1Resources(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, AttachmentsDir), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, AttachmentsDir, "README.md"), []byte("documentation"), 0o600))
	sbomPath := filepath.Join(dir, filepath.FromSlash(ComponentSBOMResourcePath("metrics")))
	require.NoError(t, os.MkdirAll(filepath.Dir(sbomPath), 0o700))
	require.NoError(t, os.WriteFile(sbomPath, []byte("sbom"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte{}, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: test-pkg
attachments:
  readme: README.md
`), 0o600))

	p := &PackageLayout{dirPath: dir}
	require.NoError(t, p.computeManifest(context.Background()))
	manifest, err := p.Manifest()
	require.NoError(t, err)

	descriptors := map[string]ocispec.Descriptor{}
	for _, descriptor := range manifest.Layers {
		descriptors[descriptor.Annotations[ocispec.AnnotationTitle]] = descriptor
	}
	attachment := descriptors[AttachmentsDir+"/README.md"]
	require.Equal(t, AttachmentsDir+"/README.md", attachment.Annotations[ocispec.AnnotationTitle])
	require.Equal(t, ResourceKindAttachment, attachment.Annotations[ResourceKindAnnotation])
	require.Equal(t, AttachmentLayerMediaTypeBlob, attachment.MediaType)
	sbom := descriptors[ComponentSBOMResourcePath("metrics")]
	require.Equal(t, ComponentSBOMResourcePath("metrics"), sbom.Annotations[ocispec.AnnotationTitle])
	require.Equal(t, ResourceKindSBOM, sbom.Annotations[ResourceKindAnnotation])
	//nolint:testifylint // application/vnd.syft+json is a media type, not encoded JSON.
	require.Equal(t, SBOMMediaTypeSyftJSON, sbom.MediaType)
}

// newTestLayout creates a minimal PackageLayout with a computed manifest.
// It writes a single known blob file and returns its contents so callers
// can verify Fetch returns the right bytes.
func newTestLayout(t *testing.T) (*PackageLayout, []byte) {
	t.Helper()
	dir := t.TempDir()

	blobContent := []byte("test blob content")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test.txt"), blobContent, 0600))

	// checksums.txt is required by computeManifest; empty means all files are hashed on-demand.
	require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte{}, 0600))

	// zarf.yaml is required; computeManifest reads it from disk for the OCI config.
	zarfYAML := "apiVersion: zarf.dev/v1alpha1\nkind: ZarfPackageConfig\nmetadata:\n  name: test-pkg\n  version: 1.0.0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte(zarfYAML), 0600))

	p := &PackageLayout{
		dirPath: dir,
		pkg: packageDefinition(v1alpha1.ZarfPackage{
			Metadata: v1alpha1.ZarfMetadata{Name: "test-pkg", Version: "1.0.0"},
			Build:    v1alpha1.ZarfBuildData{Architecture: "amd64"},
		}),
	}
	require.NoError(t, p.computeManifest(context.Background()))
	return p, blobContent
}

func TestDigest(t *testing.T) {
	t.Parallel()
	p, _ := newTestLayout(t)

	d := p.Digest()
	assert.Equal(t, "sha256:25242bc565875477a9f691d8ce135b433bb014340a46b87113d977f0c08bd728", d, "digest should match expected precomputed digest")
}

func TestComputeManifest_UsesDefinitionAPIVersionForConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte{}, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte("apiVersion: zarf.dev/v1beta1\nkind: ZarfPackageConfig\nmetadata:\n  name: test-pkg\n"), 0600))

	p := &PackageLayout{dirPath: dir}
	require.NoError(t, p.computeManifest(context.Background()))

	manifest, err := p.Manifest()
	require.NoError(t, err)
	config, err := p.Fetch(context.Background(), manifest.Config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, config.Close()) })

	var definition struct {
		APIVersion string `json:"apiVersion"`
	}
	require.NoError(t, json.NewDecoder(config).Decode(&definition))
	require.Equal(t, v1beta1.APIVersion, definition.APIVersion)
}

func TestTotalSize(t *testing.T) {
	t.Parallel()

	empty := &PackageLayout{}
	assert.Equal(t, int64(0), empty.TotalSize(), "TotalSize should be 0 before manifest is computed")

	p, _ := newTestLayout(t)
	assert.Positive(t, p.TotalSize())
}

func TestComputeManifestChunkedComponentArchive(t *testing.T) {
	t.Parallel()

	const oneMiB = 1024 * 1024
	tests := []struct {
		name       string
		size       int
		wantChunks int
	}{
		{name: "below threshold", size: oneMiB - 1, wantChunks: 0},
		{name: "equal threshold", size: oneMiB, wantChunks: 0},
		{name: "above threshold", size: 2*oneMiB + 17, wantChunks: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			componentPath := filepath.Join(dir, ComponentsDir, "demo.tar")
			require.NoError(t, os.MkdirAll(filepath.Dir(componentPath), 0o700))
			content := bytes.Repeat([]byte("z"), tt.size)
			require.NoError(t, os.WriteFile(componentPath, content, 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte{}, 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte("apiVersion: zarf.dev/v1alpha1\nkind: ZarfPackageConfig\nmetadata:\n  name: test-pkg\n  version: 1.0.0\n"), 0o600))

			pkgLayout := &PackageLayout{dirPath: dir}
			require.NoError(t, pkgLayout.computeManifest(t.Context()))
			legacyDigest := pkgLayout.Digest()
			source, err := pkgLayout.OCIContentForPublish(t.Context(), 1)
			require.NoError(t, err)
			require.Equal(t, legacyDigest, pkgLayout.Digest(), "preparing a publish source must not change the layout")
			legacySource, err := pkgLayout.OCIContentForPublish(t.Context(), 0)
			require.NoError(t, err)
			require.Equal(t, legacyDigest, legacySource.Root.Digest.String(), "disabled chunking must preserve the manifest")

			manifest, err := oci.FetchUnmarshal[oci.Manifest](t.Context(), source, json.Unmarshal, source.Root)
			require.NoError(t, err)
			chunkDescriptors := []ocispec.Descriptor{}
			for _, descriptor := range manifest.Layers {
				if descriptor.MediaType == oci.ZarfChunkLayerMediaType {
					chunkDescriptors = append(chunkDescriptors, descriptor)
				}
			}
			require.Len(t, chunkDescriptors, tt.wantChunks)
			if tt.wantChunks == 0 {
				require.Empty(t, manifest.Annotations[oci.ZarfChunkedManifestAnnotation])
				require.Equal(t, legacyDigest, source.Root.Digest.String(), "files at or below the threshold must keep the legacy manifest")
				return
			}

			require.Equal(t, oci.ZarfChunkedManifestVersion, manifest.Annotations[oci.ZarfChunkedManifestAnnotation])
			logicalFile, err := manifest.LocateFile(ComponentsDir + "/demo.tar")
			require.NoError(t, err)
			require.Len(t, logicalFile.Descriptors, tt.wantChunks)
			reconstructed := make([]byte, 0, len(content))
			for index, descriptor := range logicalFile.Descriptors {
				require.Equal(t, ComponentsDir+"/demo.tar", descriptor.Annotations[oci.ZarfChunkPathAnnotation])
				require.Equal(t, int64(index*oneMiB), mustParseInt64(t, descriptor.Annotations[oci.ZarfChunkOffsetAnnotation]))
				reader, err := source.Fetch(t.Context(), descriptor)
				require.NoError(t, err)
				chunk, err := io.ReadAll(reader)
				require.NoError(t, err)
				require.NoError(t, reader.Close())
				reconstructed = append(reconstructed, chunk...)
			}
			require.Equal(t, content, reconstructed)

			repeated, err := pkgLayout.OCIContentForPublish(t.Context(), 1)
			require.NoError(t, err)
			require.Equal(t, source.Root.Digest, repeated.Root.Digest)
		})
	}
}

func TestOCIContentForPublishRejectsChangedComponentArchive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	componentPath := filepath.Join(dir, ComponentsDir, "demo.tar")
	require.NoError(t, os.MkdirAll(filepath.Dir(componentPath), 0o700))
	original := bytes.Repeat([]byte("a"), 1024*1024+1)
	require.NoError(t, os.WriteFile(componentPath, original, 0o600))
	checksumLine := godigest.FromBytes(original).Encoded() + " " + ComponentsDir + "/demo.tar\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte(checksumLine), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte("apiVersion: zarf.dev/v1alpha1\nkind: ZarfPackageConfig\nmetadata:\n  name: test-pkg\n  version: 1.0.0\n"), 0o600))

	pkgLayout := &PackageLayout{dirPath: dir}
	require.NoError(t, pkgLayout.computeManifest(t.Context()))
	require.NoError(t, os.WriteFile(componentPath, bytes.Repeat([]byte("b"), len(original)), 0o600))
	_, err := pkgLayout.OCIContentForPublish(t.Context(), 1)
	require.ErrorContains(t, err, "digest changed after package validation")
}

func TestComputeManifestDeterministic(t *testing.T) {
	t.Parallel()
	p, _ := newTestLayout(t)
	first := p.Digest()

	require.NoError(t, p.computeManifest(context.Background()))
	assert.Equal(t, first, p.Digest(), "repeated computeManifest calls should produce the same digest")
}

func TestComputeManifestDeterministicWithDuplicateResourceContent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, AttachmentsDir), 0o700))
	for _, name := range []string{"first.md", "second.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, AttachmentsDir, name), []byte("identical documentation"), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, Checksums), []byte{}, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ZarfYAML), []byte(`apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: test-pkg
attachments:
  first: first.md
  second: second.md
`), 0o600))

	p := &PackageLayout{dirPath: dir}
	require.NoError(t, p.computeManifest(t.Context()))
	first := p.Digest()
	for range 100 {
		require.NoError(t, p.computeManifest(t.Context()))
		require.Equal(t, first, p.Digest())
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, _ := newTestLayout(t)

	t.Run("by manifest digest", func(t *testing.T) {
		desc, err := p.Resolve(ctx, p.Digest())
		require.NoError(t, err)
		assert.Equal(t, p.Digest(), desc.Digest.String())
	})

	t.Run("by package name", func(t *testing.T) {
		desc, err := p.Resolve(ctx, convert.PackageToV1alpha1(p.Definition()).Metadata.Name)
		require.NoError(t, err)
		assert.Equal(t, p.Digest(), desc.Digest.String())
	})

	t.Run("unknown reference returns ErrNotFound", func(t *testing.T) {
		_, err := p.Resolve(ctx, "sha256:0000000000000000000000000000000000000000000000000000000000000000")
		assert.ErrorIs(t, err, errdef.ErrNotFound)
	})

	t.Run("nil cache returns ErrNotFound", func(t *testing.T) {
		empty := &PackageLayout{}
		_, err := empty.Resolve(ctx, "anything")
		assert.ErrorIs(t, err, errdef.ErrNotFound)
	})
}

func TestFetch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, blobContent := newTestLayout(t)

	t.Run("manifest", func(t *testing.T) {
		r, err := p.Fetch(ctx, p.cache.desc)
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, p.cache.manifestJSON, got)
	})

	t.Run("config", func(t *testing.T) {
		r, err := p.Fetch(ctx, ocispec.Descriptor{Digest: p.cache.configDigest})
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, p.cache.configBytes, got)
	})

	t.Run("blob", func(t *testing.T) {
		// Use the deterministic digest of the known blob content written by newTestLayout.
		blobDigest := godigest.FromBytes(blobContent)
		require.Contains(t, p.cache.blobs, blobDigest, "test.txt digest should be in the blob cache")

		r, err := p.Fetch(ctx, ocispec.Descriptor{Digest: blobDigest})
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, blobContent, got)
	})

	t.Run("unknown descriptor returns ErrNotFound", func(t *testing.T) {
		unknown := ocispec.Descriptor{Digest: "sha256:0000000000000000000000000000000000000000000000000000000000000000"}
		_, err := p.Fetch(ctx, unknown)
		assert.ErrorIs(t, err, errdef.ErrNotFound)
	})

	t.Run("nil cache returns ErrNotFound", func(t *testing.T) {
		empty := &PackageLayout{}
		_, err := empty.Fetch(ctx, ocispec.Descriptor{})
		assert.ErrorIs(t, err, errdef.ErrNotFound)
	})
}

func TestExists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, _ := newTestLayout(t)

	t.Run("manifest", func(t *testing.T) {
		ok, err := p.Exists(ctx, p.cache.desc)
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("config", func(t *testing.T) {
		ok, err := p.Exists(ctx, ocispec.Descriptor{Digest: p.cache.configDigest})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("blob", func(t *testing.T) {
		var blobDigest godigest.Digest
		for d := range p.cache.blobs {
			blobDigest = d
			break
		}
		require.NotEmpty(t, blobDigest)

		ok, err := p.Exists(ctx, ocispec.Descriptor{Digest: blobDigest})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("unknown returns false", func(t *testing.T) {
		unknown := ocispec.Descriptor{Digest: "sha256:0000000000000000000000000000000000000000000000000000000000000000"}
		ok, err := p.Exists(ctx, unknown)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("nil cache returns false", func(t *testing.T) {
		empty := &PackageLayout{}
		ok, err := empty.Exists(ctx, ocispec.Descriptor{})
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func mustParseInt64(t *testing.T, value string) int64 {
	t.Helper()
	parsed, err := strconv.ParseInt(value, 10, 64)
	require.NoError(t, err)
	return parsed
}

func TestSetRegistryDigest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, _ := newTestLayout(t)

	require.NotEmpty(t, p.Digest())
	require.Positive(t, p.TotalSize())

	override := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	p.SetRegistryDigest(override)

	assert.Equal(t, override, p.Digest())
	assert.Equal(t, int64(0), p.TotalSize(), "cache should be nil after SetRegistryDigest")

	_, err := p.Resolve(ctx, override)
	assert.ErrorIs(t, err, errdef.ErrNotFound, "Resolve should return ErrNotFound after cache is cleared")
}
