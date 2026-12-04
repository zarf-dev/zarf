// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package layout

import "github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // The deprecated SDK signatures expose the original OCI types.

// Manifest returns the package's computed OCI manifest.
//
// Deprecated: As of Zarf v1.2.0, use [PackageLayout.OCIManifest].
// This method is eligible for removal starting in Zarf v1.6.0.
func (p *PackageLayout) Manifest() (*oci.Manifest, error) {
	manifest, err := p.OCIManifest()
	return (*oci.Manifest)(manifest), err
}
