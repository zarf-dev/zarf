// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package assemble

import (
	"fmt"
	"slices"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/internal/imageplatform"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/transform"
)

type manifestDeclaration struct {
	constraint imageplatform.Constraint
	digest     string
}

func parseManifestDeclarations(image api.Image) ([]manifestDeclaration, error) {
	declarations := make([]manifestDeclaration, 0, len(image.Manifests))
	for _, m := range image.Manifests {
		constraint, err := imageplatform.Parse(m.Platform)
		if err != nil {
			return nil, fmt.Errorf("image %q: platform %q is invalid: %w", image.Name, m.Platform, err)
		}
		declarations = append(declarations, manifestDeclaration{constraint: constraint, digest: m.Digest})
	}
	return declarations, nil
}

// applicableManifestDeclaration returns the manifest declaration that applies to a tag-based image on the
// package platform (linux/<arch>, any variant). Digest-based references and images without an applicable
// declaration return the zero value.
func applicableManifestDeclaration(image api.Image, refInfo transform.Image, arch string) (api.ImageManifest, error) {
	if refInfo.Digest != "" {
		return api.ImageManifest{}, nil
	}
	declarations, err := parseManifestDeclarations(image)
	if err != nil {
		return api.ImageManifest{}, err
	}
	var applicable []api.ImageManifest
	for i, d := range declarations {
		if d.constraint.AppliesTo(arch) {
			applicable = append(applicable, image.Manifests[i])
		}
	}
	switch len(applicable) {
	case 0:
		return api.ImageManifest{}, nil
	case 1:
		return applicable[0], nil
	default:
		return api.ImageManifest{}, fmt.Errorf("image %q has %d manifest declarations for platform linux/%s", image.Name, len(applicable), arch)
	}
}

type packagedManifest struct {
	digest   string
	platform ocispec.Platform
}

// loadPackagedManifests returns the platform-specific container image manifests stored for refInfo.
// Manifests without a container image config, such as generic OCI artifacts, are skipped.
func loadPackagedManifests(imagesDir string, refInfo transform.Image) ([]packagedManifest, error) {
	platformImages, err := loadOCIImagePlatforms(imagesDir, refInfo)
	if err != nil {
		return nil, err
	}
	packaged := make([]packagedManifest, 0, len(platformImages))
	for _, pi := range platformImages {
		hash, err := pi.image.Digest()
		if err != nil {
			return nil, fmt.Errorf("failed to compute manifest digest for image %q: %w", refInfo.Reference, err)
		}
		digest := hash.String()
		manifest, err := pi.image.Manifest()
		if err != nil {
			return nil, fmt.Errorf("failed to read image %q manifest %s: %w", refInfo.Reference, digest, err)
		}
		if !images.IsImageConfig(string(manifest.Config.MediaType)) {
			continue
		}
		var platform ocispec.Platform
		if pi.platform != nil && pi.platform.OS != "" && pi.platform.Architecture != "" {
			platform = ocispec.Platform{OS: pi.platform.OS, Architecture: pi.platform.Architecture, Variant: pi.platform.Variant}
		} else {
			config, err := pi.image.ConfigFile()
			if err != nil {
				return nil, fmt.Errorf("failed to read config of image %q manifest %s: %w", refInfo.Reference, digest, err)
			}
			platform = ocispec.Platform{OS: config.OS, Architecture: config.Architecture, Variant: config.Variant}
		}
		if platform.OS == "" || platform.Architecture == "" {
			return nil, fmt.Errorf("image %q manifest %s does not declare a platform", refInfo.Reference, digest)
		}
		packaged = append(packaged, packagedManifest{digest: digest, platform: platform})
	}
	return packaged, nil
}

// verifyManifestDeclarations checks image manifest declarations against the packaged manifests.
// Tag-based references only check declarations for the package platform, so one definition can
// serve every package architecture.
func verifyManifestDeclarations(image api.Image, refInfo transform.Image, packaged []packagedManifest, arch string) error {
	declarations, err := parseManifestDeclarations(image)
	if err != nil {
		return err
	}
	for _, d := range declarations {
		if refInfo.Digest == "" && !d.constraint.AppliesTo(arch) {
			continue
		}
		if d.digest != "" {
			idx := slices.IndexFunc(packaged, func(p packagedManifest) bool { return p.digest == d.digest })
			if idx == -1 {
				return fmt.Errorf("image %q: manifest %s declared for platform %s is not part of the packaged image", image.Name, d.digest, d.constraint.Declared)
			}
			if got := packaged[idx].platform; !d.constraint.Matches(got) {
				return fmt.Errorf("image %q: manifest %s has platform %s, declared %s", image.Name, d.digest, imageplatform.Format(got), d.constraint.Declared)
			}
			continue
		}
		matches := 0
		for _, p := range packaged {
			if d.constraint.Matches(p.platform) {
				matches++
			}
		}
		switch {
		case matches == 0:
			return fmt.Errorf("image %q: no packaged manifest matches declared platform %s", image.Name, d.constraint.Declared)
		case matches > 1:
			return fmt.Errorf("image %q: %d packaged manifests match declared platform %s; set a manifest digest to select one", image.Name, matches, d.constraint.Declared)
		}
	}
	return nil
}

// verifyImageManifests checks every image manifest declaration against the packaged image layout.
func verifyImageManifests(imagesDir string, components []api.Component, arch string) error {
	for _, component := range components {
		for _, image := range component.Images {
			if len(image.Manifests) == 0 {
				continue
			}
			refInfo, err := transform.ParseImageRef(image.Name)
			if err != nil {
				return fmt.Errorf("failed to create ref for image %s: %w", image.Name, err)
			}
			packaged, err := loadPackagedManifests(imagesDir, refInfo)
			if err != nil {
				return err
			}
			if err := verifyManifestDeclarations(image, refInfo, packaged, arch); err != nil {
				return fmt.Errorf("component %q: %w", component.Name, err)
			}
		}
	}
	return nil
}
