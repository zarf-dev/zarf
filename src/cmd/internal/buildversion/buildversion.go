// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package buildversion reads dependency versions from Go build information.
package buildversion

import "runtime/debug"

// Module returns the version of the module linked into the current binary.
func Module(path string) string {
	info, _ := debug.ReadBuildInfo()
	return FromInfo(info, path)
}

// FromInfo returns the linked module's version, or an empty string if unavailable.
func FromInfo(info *debug.BuildInfo, path string) string {
	if info == nil {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path != path {
			continue
		}
		if dep.Replace != nil {
			return dep.Replace.Version
		}
		return dep.Version
	}
	return ""
}
