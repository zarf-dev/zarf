// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package transform provides helper functions to transform URLs to airgap equivalents
package transform

import (
	"fmt"
	"hash/crc32"
	"strings"

	"github.com/distribution/reference"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
)

// Image represents a config for an OCI image.
type Image struct {
	Host        string
	Name        string
	Path        string
	Tag         string
	Digest      string
	Reference   string
	TagOrDigest string
}

// CRCTag returns the airgap tag Zarf assigns to an image: the original tag with a
// crc32 of the image name appended, matching the reference stored in the registry.
func CRCTag(imageName, tag string) string {
	return fmt.Sprintf("%s-zarf-%d", tag, crc32.ChecksumIEEE([]byte(imageName)))
}

// ImageTransformHost replaces the base url for an image and adds a crc32 of the original url to the end of the src (note image refs are not full URLs).
func ImageTransformHost(targetHost, srcReference string) (string, error) {
	image, err := ParseImageRef(srcReference)
	if err != nil {
		return "", err
	}

	// check if image has already been transformed
	if isAtTarget(image.Name, targetHost) {
		return srcReference, nil
	}

	// If this image is specified by digest then don't add a checksum as it will already be a specific SHA
	if image.Digest != "" {
		return fmt.Sprintf("%s/%s@%s", targetHost, image.Path, image.Digest), nil
	}

	return fmt.Sprintf("%s/%s:%s", targetHost, image.Path, CRCTag(image.Name, image.Tag)), nil
}

// ImageTransformHostWithoutChecksum replaces the base url for an image but avoids adding a checksum of the original url (note image refs are not full URLs).
func ImageTransformHostWithoutChecksum(targetHost, srcReference string) (string, error) {
	image, err := ParseImageRef(srcReference)
	if err != nil {
		return "", err
	}

	// check if image has already been transformed
	if isAtTarget(image.Name, targetHost) {
		return srcReference, nil
	}

	return fmt.Sprintf("%s/%s%s", targetHost, image.Path, image.TagOrDigest), nil
}

// isAtTarget reports whether imageName already refers to targetHost. Comparing
// full path prefixes avoids treating a registry host as transformed merely
// because it is a textual prefix of the target registry address or path.
func isAtTarget(imageName, targetHost string) bool {
	targetHost = strings.TrimSuffix(strings.TrimPrefix(targetHost, helpers.OCIURLPrefix), "/")
	return imageName == targetHost || strings.HasPrefix(imageName, targetHost+"/")
}

// ParseImageRef parses a source reference into an Image struct
func ParseImageRef(srcReference string) (Image, error) {
	srcReference = strings.TrimPrefix(srcReference, helpers.OCIURLPrefix)

	ref, err := reference.ParseAnyReference(srcReference)
	if err != nil {
		return Image{}, fmt.Errorf("unable to parse ref %s: %w", srcReference, err)
	}

	// Parse the reference into its components
	named, ok := ref.(reference.Named)
	if !ok {
		return Image{}, fmt.Errorf("unable to parse image name from %s", srcReference)
	}

	out := Image{
		Name:      named.Name(),
		Path:      reference.Path(named),
		Host:      reference.Domain(named),
		Reference: ref.String(),
	}

	// TODO(mkcp): This rewriting tag and digest code could probably be consolidated with types
	// Parse the tag and add it to digestOrReference
	if tagged, tagOK := ref.(reference.Tagged); tagOK {
		out.Tag = tagged.Tag()
		out.TagOrDigest = fmt.Sprintf(":%s", tagged.Tag())
	}

	// Parse the digest and override digestOrReference
	if digested, digOK := ref.(reference.Digested); digOK {
		out.Digest = digested.Digest().String()
		out.TagOrDigest = fmt.Sprintf("@%s", digested.Digest().String())
	}

	// If no tag or digest was provided use the default tag (latest)
	if out.TagOrDigest == "" {
		out.Tag = "latest"
		out.TagOrDigest = ":latest"
		out.Reference += ":latest"
	}

	return out, nil
}
