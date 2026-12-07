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

func fixtureImage(t *testing.T, arch string) v1.Image {
	t.Helper()
	img, err := random.Image(64, 1)
	require.NoError(t, err)
	cfg, err := img.ConfigFile()
	require.NoError(t, err)
	cfg = cfg.DeepCopy()
	cfg.OS = "linux"
	cfg.Architecture = arch
	img, err = mutate.ConfigFile(img, cfg)
	require.NoError(t, err)
	return img
}

func fixtureIndex(t *testing.T, images map[string]v1.Image, order ...string) v1.ImageIndex {
	t.Helper()
	var idx v1.ImageIndex = empty.Index
	for _, key := range order {
		img := images[key]
		cfg, err := img.ConfigFile()
		require.NoError(t, err)
		idx = mutate.AppendManifests(idx, mutate.IndexAddendum{
			Add:        img,
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: cfg.OS, Architecture: cfg.Architecture}},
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

func TestCollectImageObservations(t *testing.T) {
	t.Parallel()

	imagesDir := filepath.Join(t.TempDir(), "images")
	p, err := clayout.Write(imagesDir, empty.Index)
	require.NoError(t, err)
	appendImage := func(name string, img v1.Image) {
		require.NoError(t, p.AppendImage(img, clayout.WithAnnotations(map[string]string{ocispec.AnnotationRefName: canonicalRef(t, name)})))
	}
	appendIndex := func(name string, idx v1.ImageIndex) {
		require.NoError(t, p.AppendIndex(idx, clayout.WithAnnotations(map[string]string{ocispec.AnnotationRefName: canonicalRef(t, name)})))
	}

	app := fixtureImage(t, "amd64")
	appendImage("app:1.0", app)
	archived := fixtureImage(t, "amd64")
	appendImage("example.com/archived:1.0", archived)
	tagged := fixtureImage(t, "amd64")
	appendImage("example.com/tagged:1.0", tagged)

	multiChildren := map[string]v1.Image{"amd64": fixtureImage(t, "amd64"), "arm64": fixtureImage(t, "arm64")}
	multi := fixtureIndex(t, multiChildren, "arm64", "amd64")
	multiRef := "example.com/multi@" + digestOf(t, multi)
	appendIndex(multiRef, multi)

	dupChildren := map[string]v1.Image{"a": fixtureImage(t, "amd64"), "b": fixtureImage(t, "amd64")}
	dup := fixtureIndex(t, dupChildren, "a", "b")
	dupRef := "example.com/dup@" + digestOf(t, dup)
	appendIndex(dupRef, dup)

	// Generic OCI artifacts (e.g. `oras push`) use an empty config but may carry standard image layer media types.
	artifactLayer, err := random.Layer(64, types.OCILayer)
	require.NoError(t, err)
	artifact, err := mutate.AppendLayers(empty.Image, artifactLayer)
	require.NoError(t, err)
	artifact = mutate.ConfigMediaType(mutate.MediaType(artifact, types.OCIManifestSchema1), types.MediaType(ocispec.MediaTypeEmptyJSON))
	appendImage("example.com/artifact:1.0", artifact)

	amd64 := api.ImagePlatform{OS: "linux", Architecture: "amd64"}
	arm64 := api.ImagePlatform{OS: "linux", Architecture: "arm64"}
	appDigest := digestOf(t, app)
	multiAMD64 := digestOf(t, multiChildren["amd64"])
	multiARM64 := digestOf(t, multiChildren["arm64"])

	tests := []struct {
		name       string
		components []api.Component
		want       []api.ImageObservation
		wantErr    string
	}{
		{
			name: "aliases across components and archive images keep declared references",
			components: []api.Component{
				{Name: "a", Images: []api.Image{{Name: "app:1.0"}}},
				{Name: "b", Images: []api.Image{{Name: "docker.io/library/app:1.0"}}, ImageArchives: []api.ImageArchive{{
					Path: "images.tar", Images: []api.ArchiveImage{{Name: "example.com/archived:1.0"}},
				}}},
			},
			want: []api.ImageObservation{
				{Component: "a", Reference: "app:1.0", Platform: amd64, Digest: appDigest},
				{Component: "b", Reference: "docker.io/library/app:1.0", Platform: amd64, Digest: appDigest},
				{Component: "b", Reference: "example.com/archived:1.0", Platform: amd64, Digest: digestOf(t, archived)},
			},
		},
		{
			name:       "preserved index records every platform sorted",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: multiRef}}}},
			want: []api.ImageObservation{
				{Component: "c", Reference: multiRef, Platform: amd64, Digest: multiAMD64},
				{Component: "c", Reference: multiRef, Platform: arm64, Digest: multiARM64},
			},
		},
		{
			name: "tag reference ignores declarations for other platforms",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: "example.com/tagged:1.0", Manifests: []api.ImageManifest{
				{Platform: amd64, Digest: digestOf(t, tagged)},
				{Platform: arm64},
			}}}}},
			want: []api.ImageObservation{
				{Component: "c", Reference: "example.com/tagged:1.0", Platform: amd64, Digest: digestOf(t, tagged)},
			},
		},
		{
			name: "pinned digest missing from layout",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: "example.com/tagged:1.0", Manifests: []api.ImageManifest{
				{Platform: amd64, Digest: appDigest},
			}}}}},
			wantErr: `component "c": image "example.com/tagged:1.0": manifest ` + appDigest + ` declared for platform linux/amd64 is not part of the packaged image`,
		},
		{
			name: "declared digest has a different platform",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: multiRef, Manifests: []api.ImageManifest{
				{Platform: amd64, Digest: multiARM64},
			}}}}},
			wantErr: "has platform linux/arm64, declared linux/amd64",
		},
		{
			name: "declared platform missing from index",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: multiRef, Manifests: []api.ImageManifest{
				{Platform: api.ImagePlatform{OS: "linux", Architecture: "s390x"}},
			}}}}},
			wantErr: "no packaged manifest matches declared platform linux/s390x",
		},
		{
			name: "ambiguous platform requires digest",
			components: []api.Component{{Name: "c", Images: []api.Image{{Name: dupRef, Manifests: []api.ImageManifest{
				{Platform: amd64},
			}}}}},
			wantErr: "2 packaged manifests match declared platform linux/amd64; set a manifest digest",
		},
		{
			name:       "repeated image in one component records once",
			components: []api.Component{{Name: "a", Images: []api.Image{{Name: "app:1.0"}, {Name: "app:1.0"}}}},
			want: []api.ImageObservation{
				{Component: "a", Reference: "app:1.0", Platform: amd64, Digest: appDigest},
			},
		},
		{
			name:       "OCI artifact with image layers records nothing",
			components: []api.Component{{Name: "a", Images: []api.Image{{Name: "example.com/artifact:1.0"}, {Name: "app:1.0"}}}},
			want: []api.ImageObservation{
				{Component: "a", Reference: "app:1.0", Platform: amd64, Digest: appDigest},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := collectImageObservations(imagesDir, tt.components, "amd64")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestPinnedManifestDigest(t *testing.T) {
	t.Parallel()
	const (
		digestA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		digestB = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)
	amd64 := api.ImagePlatform{OS: "linux", Architecture: "amd64"}
	arm64 := api.ImagePlatform{OS: "linux", Architecture: "arm64"}
	tests := []struct {
		name    string
		image   api.Image
		want    string
		wantErr string
	}{
		{
			name: "tag reference returns applicable digest",
			image: api.Image{Name: "example.com/app:1.0", Manifests: []api.ImageManifest{
				{Platform: arm64, Digest: digestB},
				{Platform: amd64, Digest: digestA},
			}},
			want: digestA,
		},
		{
			name: "digest reference ignores declarations",
			image: api.Image{Name: "example.com/app@" + digestB, Manifests: []api.ImageManifest{
				{Platform: amd64, Digest: digestA},
			}},
		},
		{
			name: "multiple applicable declarations",
			image: api.Image{Name: "example.com/app:1.0", Manifests: []api.ImageManifest{
				{Platform: amd64, Digest: digestA},
				{Platform: amd64, Digest: digestB},
			}},
			wantErr: `image "example.com/app:1.0" has 2 manifest declarations for platform linux/amd64`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			refInfo, err := transform.ParseImageRef(tt.image.Name)
			require.NoError(t, err)
			got, err := pinnedManifestDigest(tt.image, refInfo, "amd64")
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
