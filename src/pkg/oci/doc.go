// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package oci provides OCI registry clients and descriptor helpers.
//
// Use [NewRepository] to resolve and publish OCI artifacts.
// Use [NewOrasRemote] with [WithRetryPolicy] for resumable blob reads.
package oci
