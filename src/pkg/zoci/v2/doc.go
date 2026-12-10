// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci provides Zarf package operations in OCI registries using ORAS Go v3.
//
// To pull layers from a specific revision, pass the descriptor returned by
// FetchRootSnapshot to [Remote.PullPackage].
package zoci
