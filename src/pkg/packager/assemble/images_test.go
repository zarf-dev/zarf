// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package assemble

import (
	"path/filepath"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	clayout "github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/types"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/transform"
)

func fixtureImage(t *testing.T, arch, variant string) v1.Image {
	t.Helper()
	img, err := random.Image(64, 1)
	require.NoError(t, err)
	cfg, err := img.ConfigFile()
	require.NoError(t, err)
	cfg = cfg.DeepCopy()
	cfg.OS = "linux"
	cfg.Architecture = arch
	cfg.Variant = variant
	img, err = mutate.ConfigFile(img, cfg)
	require.NoError(t, err)
	return img
}

func fixtureIndex(t *testing.T, images ...v1.Image) v1.ImageIndex {
	t.Helper()
	var idx v1.ImageIndex = empty.Index
	for _, img := range images {
		cfg, err := img.ConfigFile()
		require.NoError(t, err)
		idx = mutate.AppendManifests(idx, mutate.IndexAddendum{
			Add:        img,
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: cfg.OS, Architecture: cfg.Architecture, Variant: cfg.Variant}},
		})
	}
	return idx
}

func digestOf(t *testing.T, d interface{ Digest() (v1.Hash, error) }) string {
	t.Helper()
	h, err := d.Digest()
	require.NoError(t, err)
	return h.String()
}

func canonicalRef(t *testing.T, name string) string {
	t.Helper()
	ref, err := transform.ParseImageRef(name)
	require.NoError(t, err)
	return ref.Reference
}

func TestVerifyImageManifests(t *testing.T) {
	t.Parallel()

	imagesDir := filepath.Join(t.TempDir(), "images")
	p, err := clayout.Write(imagesDir, empty.Index)
	require.NoError(t, err)
	appendImage := func(name string, img v1.Image) {
		require.NoError(t, p.AppendImage(img, clayout.WithAnnotations(map[string]string{ocispec.AnnotationRefName: canonicalRef(t, name)})))
	}
	appendIndex := func(name string, idx v1.ImageIndex) string {
		ref := name + "@" + digestOf(t, idx)
		require.NoError(t, p.AppendIndex(idx, clayout.WithAnnotations(map[string]string{ocispec.AnnotationRefName: canonicalRef(t, ref)})))
		return ref
	}

	tagged := fixtureImage(t, "amd64", "")
	appendImage("example.com/tagged:1.0", tagged)
	otherDigest := digestOf(t, fixtureImage(t, "amd64", ""))

	multiAMD64, multiARM64 := fixtureImage(t, "amd64", ""), fixtureImage(t, "arm64", "v8")
	multiRef := appendIndex("example.com/multi", fixtureIndex(t, multiARM64, multiAMD64))
	dupRef := appendIndex("example.com/dup", fixtureIndex(t, fixtureImage(t, "amd64", ""), fixtureImage(t, "amd64", "")))
	armV6, armV7 := fixtureImage(t, "arm", "v6"), fixtureImage(t, "arm", "v7")
	armRef := appendIndex("example.com/arm", fixtureIndex(t, armV6, armV7))

	// Generic OCI artifacts (e.g. `oras push`) use an empty config but may carry standard image layer media types.
	artifactLayer, err := random.Layer(64, types.OCILayer)
	require.NoError(t, err)
	artifact, err := mutate.AppendLayers(empty.Image, artifactLayer)
	require.NoError(t, err)
	artifact = mutate.ConfigMediaType(mutate.MediaType(artifact, types.OCIManifestSchema1), types.MediaType(ocispec.MediaTypeEmptyJSON))
	appendImage("example.com/artifact:1.0", artifact)

	image := func(name string, manifests ...api.ImageManifest) []api.Component {
		return []api.Component{{Name: "c", Images: []api.Image{{Name: name, Manifests: manifests}}}}
	}
	tests := []struct {
		name       string
		components []api.Component
		wantErr    string
	}{
		{
			name: "images without declarations are not inspected",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: "example.com/not-in-layout:1.0"}}, ImageArchives: []api.ImageArchive{{
				Path: "images.tar", Images: []api.ArchiveImage{{Name: "example.com/also-missing:1.0"}},
			}}}},
		},
		{
			name: "tag reference ignores declarations for other platforms",
			components: image("example.com/tagged:1.0",
				api.ImageManifest{Platform: "linux/amd64", Digest: digestOf(t, tagged)},
				api.ImageManifest{Platform: "linux/arm64"},
			),
		},
		{
			name:       "architecture aliases normalize",
			components: image(multiRef, api.ImageManifest{Platform: "linux/x86_64", Digest: digestOf(t, multiAMD64)}),
		},
		{
			name: "omitted and default variants match a v8 arm64 manifest",
			components: image(multiRef,
				api.ImageManifest{Platform: "linux/arm64"},
				api.ImageManifest{Platform: "linux/arm64/v8", Digest: digestOf(t, multiARM64)},
			),
		},
		{
			name:       "declared variant selects one manifest",
			components: image(armRef, api.ImageManifest{Platform: "linux/arm/v7"}),
		},
		{
			name:       "omitted variant matches every variant",
			components: image(armRef, api.ImageManifest{Platform: "linux/arm"}),
			wantErr:    "2 packaged manifests match declared platform linux/arm; set a manifest digest",
		},
		{
			name:       "declared variant must match the pinned manifest",
			components: image(armRef, api.ImageManifest{Platform: "linux/arm/v7", Digest: digestOf(t, armV6)}),
			wantErr:    "has platform linux/arm/v6, declared linux/arm/v7",
		},
		{
			name:       "pinned digest missing from layout",
			components: image("example.com/tagged:1.0", api.ImageManifest{Platform: "linux/amd64", Digest: otherDigest}),
			wantErr:    `component "c": image "example.com/tagged:1.0": manifest ` + otherDigest + ` declared for platform linux/amd64 is not part of the packaged image`,
		},
		{
			name:       "declared digest has a different platform",
			components: image(multiRef, api.ImageManifest{Platform: "linux/amd64", Digest: digestOf(t, multiARM64)}),
			wantErr:    "has platform linux/arm64/v8, declared linux/amd64",
		},
		{
			name:       "declared platform missing from index",
			components: image(multiRef, api.ImageManifest{Platform: "linux/s390x"}),
			wantErr:    "no packaged manifest matches declared platform linux/s390x",
		},
		{
			name:       "ambiguous platform requires digest",
			components: image(dupRef, api.ImageManifest{Platform: "linux/amd64"}),
			wantErr:    "2 packaged manifests match declared platform linux/amd64; set a manifest digest",
		},
		{
			name:       "OCI artifact has no platform to match",
			components: image("example.com/artifact:1.0", api.ImageManifest{Platform: "linux/amd64"}),
			wantErr:    "no packaged manifest matches declared platform linux/amd64",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := verifyImageManifests(imagesDir, tt.components, "amd64")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestApplicableManifestDeclaration(t *testing.T) {
	t.Parallel()
	const (
		digestA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		digestB = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)
	tests := []struct {
		name    string
		image   api.Image
		arch    string
		want    api.ImageManifest
		wantErr string
	}{
		{
			name: "tag reference returns applicable declaration",
			image: api.Image{Name: "example.com/app:1.0", Manifests: []api.ImageManifest{
				{Platform: "linux/arm64", Digest: digestB},
				{Platform: "linux/amd64", Digest: digestA},
			}},
			arch: "amd64",
			want: api.ImageManifest{Platform: "linux/amd64", Digest: digestA},
		},
		{
			name: "declared variant applies to its architecture",
			image: api.Image{Name: "example.com/app:1.0", Manifests: []api.ImageManifest{
				{Platform: "linux/arm64/v8", Digest: digestB},
			}},
			arch: "arm64",
			want: api.ImageManifest{Platform: "linux/arm64/v8", Digest: digestB},
		},
		{
			name: "undigested declaration is returned for selection",
			image: api.Image{Name: "example.com/app:1.0", Manifests: []api.ImageManifest{
				{Platform: "linux/amd64"},
				{Platform: "linux/arm/v6"},
			}},
			arch: "arm",
			want: api.ImageManifest{Platform: "linux/arm/v6"},
		},
		{
			name: "digest reference ignores declarations",
			image: api.Image{Name: "example.com/app@" + digestB, Manifests: []api.ImageManifest{
				{Platform: "linux/amd64", Digest: digestA},
			}},
			arch: "amd64",
		},
		{
			name: "multiple applicable declarations",
			image: api.Image{Name: "example.com/app:1.0", Manifests: []api.ImageManifest{
				{Platform: "linux/amd64", Digest: digestA},
				{Platform: "linux/x86_64", Digest: digestB},
			}},
			arch:    "amd64",
			wantErr: `image "example.com/app:1.0" has 2 manifest declarations for platform linux/amd64`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			refInfo, err := transform.ParseImageRef(tt.image.Name)
			require.NoError(t, err)
			got, err := applicableManifestDeclaration(tt.image, refInfo, tt.arch)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
