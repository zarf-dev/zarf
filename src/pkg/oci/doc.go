// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package oci provides Zarf's ORAS registry client and OCI descriptor helpers.
//
// Use [NewOrasRemote] to configure registry access.
// [WithRetryPolicy] enables resumable blob reads.
//
// Deprecated: As of Zarf v1.2.0, use github.com/zarf-dev/zarf/src/pkg/ociv2.
// This package is eligible for removal starting in Zarf v1.6.0.
package oci
