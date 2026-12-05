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

func TestPackageValidateVersionFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pkg     api.Package
		wantErr string
	}{
		{
			name:    "legacy package with omitted apiVersion rejects omitted image source",
			pkg:     api.Package{Components: []api.Component{{Images: []api.Image{{Name: "example.com/app:1"}}}}},
			wantErr: "components[0].images[0].source must be \"registry-daemon-fallback\" in " + v1alpha1.APIVersion,
		},
		{
			name: "v1alpha1 accepts registry daemon fallback",
			pkg: api.Package{APIVersion: v1alpha1.APIVersion, Components: []api.Component{{Images: []api.Image{{
				Name: "example.com/app:1", Source: api.ImageSourceRegistryDaemonFallback,
			}}}}},
		},
		{
			name:    "v1alpha1 rejects registry image source",
			pkg:     api.Package{APIVersion: v1alpha1.APIVersion, Components: []api.Component{{Images: []api.Image{{Name: "example.com/app:1", Source: api.ImageSourceRegistry}}}}},
			wantErr: "components[0].images[0].source must be \"registry-daemon-fallback\" in " + v1alpha1.APIVersion,
		},
		{
			name: "v1alpha1 rejects image manifests",
			pkg: api.Package{APIVersion: v1alpha1.APIVersion, Components: []api.Component{{Images: []api.Image{{
				Name: "example.com/app:1", Source: api.ImageSourceRegistryDaemonFallback,
				Manifests: []api.ImageManifest{{Platform: api.ImagePlatform{OS: "linux", Architecture: "amd64"}}},
			}}}}},
			wantErr: "components[0].images[0].manifests is not supported in " + v1alpha1.APIVersion,
		},
		{
			name: "v1alpha1 rejects build images",
			pkg: api.Package{APIVersion: v1alpha1.APIVersion, Build: api.BuildData{Images: []api.ImageObservation{{
				Component: "app", Reference: "example.com/app:1",
				Platform: api.ImagePlatform{OS: "linux", Architecture: "amd64"},
				Digest:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
			}}}},
			wantErr: "build.images is not supported in " + v1alpha1.APIVersion,
		},
		{
			name: "v1alpha1 rejects multiple imports",
			pkg: api.Package{APIVersion: v1alpha1.APIVersion, Components: []api.Component{{
				Import: api.ComponentImport{Local: []api.ComponentImportLocal{{Path: "a"}, {Path: "b"}}},
			}}},
			wantErr: "components[0].import (multiple sources)",
		},
		{
			name: "v1beta1 accepts image source and annotations",
			pkg: api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{
				Annotations: map[string]string{"url": "https://example.com", "other": "value"},
			}, Components: []api.Component{{Images: []api.Image{{Name: "example.com/app:1", Source: "daemon"}}}}},
		},
		{
			name:    "v1beta1 rejects legacy URL",
			pkg:     api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{URL: "https://example.com"}},
			wantErr: "metadata.url is not supported in " + v1beta1.APIVersion,
		},
		{
			name:    "v1beta1 rejects legacy image",
			pkg:     api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{Image: "image.png"}},
			wantErr: "metadata.image is not supported in " + v1beta1.APIVersion,
		},
		{
			name:    "v1beta1 rejects legacy authors",
			pkg:     api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{Authors: "author"}},
			wantErr: "metadata.authors is not supported in " + v1beta1.APIVersion,
		},
		{
			name:    "v1beta1 rejects legacy documentation",
			pkg:     api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{Documentation: "docs"}},
			wantErr: "metadata.documentation is not supported in " + v1beta1.APIVersion,
		},
		{
			name:    "v1beta1 rejects legacy source",
			pkg:     api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{Source: "source"}},
			wantErr: "metadata.source is not supported in " + v1beta1.APIVersion,
		},
		{
			name:    "v1beta1 rejects legacy vendor",
			pkg:     api.Package{APIVersion: v1beta1.APIVersion, Metadata: api.PackageMetadata{Vendor: "vendor"}},
			wantErr: "metadata.vendor is not supported in " + v1beta1.APIVersion,
		},
		{
			name: "v1beta1 rejects package legacy fields",
			pkg: api.Package{APIVersion: v1beta1.APIVersion,
				Variables: []api.InteractiveVariable{{}}, Constants: []api.Constant{{}}},
			wantErr: "variables is not supported in " + v1beta1.APIVersion,
		},
		{
			name: "v1beta1 rejects data injections",
			pkg: api.Package{APIVersion: v1beta1.APIVersion, Components: []api.Component{{
				DataInjections: []api.ZarfDataInjection{{Source: "file"}},
			}}},
			wantErr: "components[0].dataInjections",
		},
		{
			name: "v1beta1 rejects legacy chart fields",
			pkg: api.Package{APIVersion: v1beta1.APIVersion, Components: []api.Component{{
				Charts: []api.Chart{{LegacyVersion: "1.0.0"}},
			}}},
			wantErr: "components[0].charts[0].legacyVersion",
		},
		{
			name: "v1beta1 rejects legacy action fields",
			pkg: api.Package{APIVersion: v1beta1.APIVersion, Components: []api.Component{{
				Actions: api.ComponentActions{OnDeploy: api.ActionSet{
					After:  []api.Action{{Cmd: "echo after"}},
					Before: []api.Action{{SetVariables: []api.Variable{{Name: "OLD"}}}},
				}},
			}}},
			wantErr: "components[0].actions.onDeploy.after",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.pkg.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
		})
	}
}
