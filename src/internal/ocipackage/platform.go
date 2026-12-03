// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ocipackage

import ocispec "github.com/opencontainers/image-spec/specs-go/v1"

// MultiOS is the OCI platform OS used for Zarf packages.
const MultiOS = "multi"

// PlatformForArch returns the OCI platform for a Zarf package architecture.
func PlatformForArch(arch string) ocispec.Platform {
	return ocispec.Platform{OS: MultiOS, Architecture: arch}
}
