// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package layout

import "github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // The deprecated SDK signatures expose the original OCI types.

// Manifest returns the package's computed OCI manifest.
//
// Deprecated: Use [PackageLayout.OCIManifest].
//
// TODO: remove after v1.5.0
func (p *PackageLayout) Manifest() (*oci.Manifest, error) {
	manifest, err := p.OCIManifest()
	if err != nil {
		return nil, err
	}
	return &oci.Manifest{Manifest: *manifest}, nil
}
