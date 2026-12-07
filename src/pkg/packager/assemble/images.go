// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package assemble

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/transform"
)

// pinnedManifestDigest returns the digest pinned by the manifest declaration that applies to a
// tag-based image on the package platform (linux/<arch>). Digest-based references return "".
func pinnedManifestDigest(image api.Image, refInfo transform.Image, arch string) (string, error) {
	if refInfo.Digest != "" {
		return "", nil
	}
	platform := api.ImagePlatform{OS: "linux", Architecture: arch}
	var applicable []api.ImageManifest
	for _, m := range image.Manifests {
		if m.Platform == platform {
			applicable = append(applicable, m)
		}
	}
	switch len(applicable) {
	case 0:
		return "", nil
	case 1:
		return applicable[0].Digest, nil
	default:
		return "", fmt.Errorf("image %q has %d manifest declarations for platform %s", image.Name, len(applicable), platform)
	}
}

type packagedManifest struct {
	digest   string
	platform api.ImagePlatform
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
		var platform api.ImagePlatform
		if pi.platform != nil && pi.platform.OS != "" && pi.platform.Architecture != "" {
			platform = api.ImagePlatform{OS: pi.platform.OS, Architecture: pi.platform.Architecture}
		} else {
			config, err := pi.image.ConfigFile()
			if err != nil {
				return nil, fmt.Errorf("failed to read config of image %q manifest %s: %w", refInfo.Reference, digest, err)
			}
			platform = api.ImagePlatform{OS: config.OS, Architecture: config.Architecture}
		}
		if platform.OS == "" || platform.Architecture == "" {
			return nil, fmt.Errorf("image %q manifest %s does not declare a platform", refInfo.Reference, digest)
		}
		packaged = append(packaged, packagedManifest{digest: digest, platform: platform})
	}
	slices.SortFunc(packaged, func(a, b packagedManifest) int {
		return cmp.Or(
			cmp.Compare(a.platform.OS, b.platform.OS),
			cmp.Compare(a.platform.Architecture, b.platform.Architecture),
			cmp.Compare(a.digest, b.digest),
		)
	})
	return packaged, nil
}

// verifyManifestDeclarations checks image manifest declarations against the packaged manifests.
// Tag-based references only check declarations for the package platform, so one definition can
// serve every package architecture.
func verifyManifestDeclarations(image api.Image, refInfo transform.Image, packaged []packagedManifest, arch string) error {
	packagePlatform := api.ImagePlatform{OS: "linux", Architecture: arch}
	for _, m := range image.Manifests {
		if refInfo.Digest == "" && m.Platform != packagePlatform {
			continue
		}
		if m.Digest != "" {
			idx := slices.IndexFunc(packaged, func(p packagedManifest) bool { return p.digest == m.Digest })
			if idx == -1 {
				return fmt.Errorf("image %q: manifest %s declared for platform %s is not part of the packaged image", image.Name, m.Digest, m.Platform)
			}
			if got := packaged[idx].platform; got != m.Platform {
				return fmt.Errorf("image %q: manifest %s has platform %s, declared %s", image.Name, m.Digest, got, m.Platform)
			}
			continue
		}
		matches := 0
		for _, p := range packaged {
			if p.platform == m.Platform {
				matches++
			}
		}
		switch {
		case matches == 0:
			return fmt.Errorf("image %q: no packaged manifest matches declared platform %s", image.Name, m.Platform)
		case matches > 1:
			return fmt.Errorf("image %q: %d packaged manifests match declared platform %s; set a manifest digest to select one", image.Name, matches, m.Platform)
		}
	}
	return nil
}

// collectImageObservations verifies manifest declarations against the packaged image layout and returns
// one observation per distinct component, declared reference, and packaged platform-specific manifest.
func collectImageObservations(imagesDir string, components []api.Component, arch string) ([]api.ImageObservation, error) {
	var observations []api.ImageObservation
	seen := map[api.ImageObservation]struct{}{}
	record := func(component api.Component, image api.Image, verify bool) error {
		refInfo, err := transform.ParseImageRef(image.Name)
		if err != nil {
			return fmt.Errorf("failed to create ref for image %s: %w", image.Name, err)
		}
		packaged, err := loadPackagedManifests(imagesDir, refInfo)
		if err != nil {
			return err
		}
		if verify {
			if err := verifyManifestDeclarations(image, refInfo, packaged, arch); err != nil {
				return fmt.Errorf("component %q: %w", component.Name, err)
			}
		}
		for _, p := range packaged {
			observation := api.ImageObservation{
				Component: component.Name,
				Reference: image.Name,
				Platform:  p.platform,
				Digest:    p.digest,
			}
			if _, exists := seen[observation]; exists {
				continue
			}
			seen[observation] = struct{}{}
			observations = append(observations, observation)
		}
		return nil
	}
	for _, component := range components {
		for _, image := range component.Images {
			if err := record(component, image, true); err != nil {
				return nil, err
			}
		}
		for _, archive := range component.ImageArchives {
			for _, image := range archive.Images {
				if err := record(component, api.Image{Name: image.Name}, false); err != nil {
					return nil, err
				}
			}
		}
	}
	return observations, nil
}
