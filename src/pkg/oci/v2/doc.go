// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package oci resolves, reads, and publishes OCI manifests and indexes.
// Use [NewRemote] to connect to a repository. Upload content by digest with
// [Remote.PushGraph] and apply a tag when it is ready to publish.
package oci
