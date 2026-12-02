// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	"oras.land/oras-go/v2/registry"
)

// NormalizeOCISource adds the OCI scheme to valid registry references.
func NormalizeOCISource(source string) string {
	if helpers.IsOCIURL(source) || strings.Contains(source, "://") {
		return source
	}
	if strings.HasSuffix(source, ".tar.zst") || strings.HasSuffix(source, ".tar") || strings.Contains(source, ".part000") {
		return source
	}

	if _, err := oci.ParseReference(source); err == nil {
		return helpers.OCIURLPrefix + source
	}
	return source
}

// ReferenceFromMetadata returns a reference for the given metadata.
//
// Deprecated: Use [PackageReferenceFromMetadata] with zero-value options.
func ReferenceFromMetadata(registryLocation string, pkg api.Package) (registry.Reference, error) {
	ref, err := PackageReferenceFromMetadata(registryLocation, pkg, ReferenceFromMetadataOptions{})
	return registry.Reference{Registry: ref.Registry, Repository: ref.Repository, Reference: ref.GetReference()}, err
}

// ReferenceFromMetadataOptions provides extensible options
type ReferenceFromMetadataOptions struct {
	// Tag specifies the OCI reference to use instead of package.metadata.version
	Tag string
}

// ReferenceFromMetadataWithOptions returns a reference for the given metadata with optional overrides.
//
// Deprecated: Use [PackageReferenceFromMetadata].
func ReferenceFromMetadataWithOptions(registryLocation string, pkg api.Package, opts ReferenceFromMetadataOptions) (registry.Reference, error) {
	ref, err := PackageReferenceFromMetadata(registryLocation, pkg, opts)
	return registry.Reference{Registry: ref.Registry, Repository: ref.Repository, Reference: ref.GetReference()}, err
}

// PackageReferenceFromMetadata builds the publish reference from package metadata
// and an optional tag override.
func PackageReferenceFromMetadata(registryLocation string, pkg api.Package, opts ReferenceFromMetadataOptions) (oci.Reference, error) {
	// Explicit requirement for version in order to publish
	if len(pkg.Metadata.Version) == 0 {
		return oci.Reference{}, errors.New("version is required for publishing")
	}
	if !strings.HasSuffix(registryLocation, "/") {
		registryLocation = registryLocation + "/"
	}
	// Use the explicit tag if provided
	// do not include flavor if provided
	tag := pkg.Metadata.Version
	if opts.Tag != "" {
		tag = opts.Tag
	} else {
		if pkg.Build.Flavor != "" {
			tag = fmt.Sprintf("%s-%s", tag, pkg.Build.Flavor)
		}
	}

	raw := fmt.Sprintf("%s%s:%s", registryLocation, pkg.Metadata.Name, tag)

	ref, err := oci.ParseReference(raw)
	if err != nil {
		return oci.Reference{}, fmt.Errorf("failed to parse %s: %w", strings.TrimPrefix(raw, helpers.OCIURLPrefix), err)
	}
	return ref, nil
}
