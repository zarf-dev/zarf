// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package imageplatform parses and matches image manifest platform declarations.
package imageplatform

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/containerd/platforms"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// declarationPattern matches the v1beta1 schema pattern for manifest platforms.
var declarationPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)?$`)

// Constraint is a parsed "os/architecture[/variant]" platform declaration.
type Constraint struct {
	// Declared is the platform string as authored.
	Declared string
	// platform holds the normalized OS, architecture, and variant.
	platform ocispec.Platform
	// anyVariant is true when the declaration omits the variant.
	anyVariant bool
}

// Parse parses an "os/architecture[/variant]" declaration. OS and architecture are required, and
// equivalent aliases such as linux/x86_64 and linux/amd64 normalize to the same constraint.
func Parse(declared string) (Constraint, error) {
	if !declarationPattern.MatchString(declared) {
		return Constraint{}, fmt.Errorf("must have the form os/architecture[/variant]")
	}
	p, err := platforms.Parse(declared)
	if err != nil {
		return Constraint{}, err
	}
	return Constraint{
		Declared:   declared,
		platform:   platforms.Normalize(p),
		anyVariant: strings.Count(declared, "/") == 1,
	}, nil
}

// Matches reports whether p satisfies the constraint. OS and architecture must match after normalization,
// and a declared variant must match the normalized variant of p.
func (c Constraint) Matches(p ocispec.Platform) bool {
	p = platforms.Normalize(p)
	return p.OS == c.platform.OS && p.Architecture == c.platform.Architecture && (c.anyVariant || p.Variant == c.platform.Variant)
}

// AppliesTo reports whether the constraint selects images for a package that resolves linux/<arch>
// images, regardless of variant.
func (c Constraint) AppliesTo(arch string) bool {
	p := platforms.Normalize(ocispec.Platform{OS: "linux", Architecture: arch})
	return c.platform.OS == p.OS && c.platform.Architecture == p.Architecture
}

// Key identifies equivalent constraints: the same normalized OS and architecture with the same declared
// variant, or with the variant omitted.
func (c Constraint) Key() string {
	if c.anyVariant {
		return c.platform.OS + "/" + c.platform.Architecture
	}
	return c.platform.OS + "/" + c.platform.Architecture + "/" + c.platform.Variant + "!"
}
