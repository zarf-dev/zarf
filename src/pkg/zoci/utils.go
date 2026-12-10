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
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
)

// NormalizeOCISource adds the OCI scheme to valid registry references.
func NormalizeOCISource(source string) string {
	if helpers.IsOCIURL(source) || strings.Contains(source, "://") {
		return source
	}
	if strings.HasSuffix(source, ".tar.zst") || strings.HasSuffix(source, ".tar") || strings.Contains(source, ".part000") {
		return source
	}

	if _, err := ref.Parse(source); err == nil {
		return helpers.OCIURLPrefix + source
	}
	return source
}

// ReferenceFromMetadataOptions provides extensible options
type ReferenceFromMetadataOptions struct {
	// Tag specifies the OCI reference to use instead of package.metadata.version
	Tag string
}

// PackageReference builds an artifact reference from a registry or
// namespace and package metadata, with an optional tag override.
func PackageReference(destination ref.Namespace, pkg api.Package, opts ReferenceFromMetadataOptions) (ref.Reference, error) {
	// Explicit requirement for version in order to publish
	if len(pkg.Metadata.Version) == 0 {
		return ref.Reference{}, errors.New("version is required for publishing")
	}
	if err := destination.Validate(); err != nil {
		return ref.Reference{}, fmt.Errorf("invalid publishing destination: %w", err)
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

	repository := pkg.Metadata.Name
	if destination.Path() != "" {
		repository = destination.Path() + "/" + repository
	}
	reference, err := ref.NewReference(destination.Registry(), repository, tag, "")
	if err != nil {
		return ref.Reference{}, fmt.Errorf("failed to parse %s/%s:%s: %w", destination.Registry(), repository, tag, err)
	}
	return reference, nil
}
