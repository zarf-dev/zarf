// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package imageplatform parses and matches image manifest platform declarations.
package imageplatform

import (
	"fmt"
	"path"
	"regexp"
	"strings"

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
	parts := strings.Split(declared, "/")
	p := ocispec.Platform{OS: parts[0], Architecture: parts[1]}
	if len(parts) == 3 {
		p.Variant = parts[2]
	}
	normalized := normalize(p)
	// A variant is declared when written or implied by an architecture alias such as armhf (arm/v7). The
	// default variant normalization assigns to a bare architecture, such as arm/v7 for arm, is not declared.
	impliedVariant := normalized.Variant != "" && strings.ToLower(p.Architecture) != normalized.Architecture
	return Constraint{
		Declared:   declared,
		platform:   normalized,
		anyVariant: len(parts) == 2 && !impliedVariant,
	}, nil
}

// Matches reports whether p satisfies the constraint. OS and architecture must match after normalization,
// and a declared variant must match the normalized variant of p.
func (c Constraint) Matches(p ocispec.Platform) bool {
	p = normalize(p)
	return p.OS == c.platform.OS && p.Architecture == c.platform.Architecture && (c.anyVariant || p.Variant == c.platform.Variant)
}

// AppliesTo reports whether the constraint selects images for a package that resolves linux/<arch>
// images, regardless of variant.
func (c Constraint) AppliesTo(arch string) bool {
	p := normalize(ocispec.Platform{OS: "linux", Architecture: arch})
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

// Format returns p as "os/architecture[/variant]".
func Format(p ocispec.Platform) string {
	return path.Join(p.OS, p.Architecture, p.Variant)
}

func normalize(p ocispec.Platform) ocispec.Platform {
	p.OS = normalizeOS(p.OS)
	p.Architecture, p.Variant = normalizeArch(p.Architecture, p.Variant)
	return p
}

// Source: https://github.com/containerd/platforms/blob/v1.0.0-rc.5/database.go
// SPDX-License-Identifier: Apache-2.0
// Copyright The containerd Authors.
// Minor edits: an empty OS stays empty instead of defaulting to the host OS.
func normalizeOS(os string) string {
	os = strings.ToLower(os)
	switch os {
	case "macos":
		os = "darwin"
	}
	return os
}

// Source: https://github.com/containerd/platforms/blob/v1.0.0-rc.5/database.go
// SPDX-License-Identifier: Apache-2.0
// Copyright The containerd Authors.
func normalizeArch(arch, variant string) (string, string) {
	arch, variant = strings.ToLower(arch), strings.ToLower(variant)
	switch arch {
	case "i386":
		arch = "386"
		variant = ""
	case "x86_64", "x86-64", "amd64":
		arch = "amd64"
		if variant == "v1" {
			variant = ""
		}
	case "aarch64", "arm64":
		arch = "arm64"
		switch variant {
		case "8", "v8", "v8.0":
			variant = ""
		case "9", "9.0", "v9.0":
			variant = "v9"
		}
	case "armhf":
		arch = "arm"
		variant = "v7"
	case "armel":
		arch = "arm"
		variant = "v6"
	case "arm":
		switch variant {
		case "", "7":
			variant = "v7"
		case "5", "6", "8":
			variant = "v" + variant
		}
	}
	return arch, variant
}
