// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package oci resolves and transfers OCI artifacts. Use [NewRemote] to connect
// to a repository, [Remote.Fetch] to stream content, and [Remote.PullGraph] to
// download a complete artifact. Upload by digest with [Remote.PushGraph] and
// apply a tag with [Remote.Tag] when the artifact is ready to publish.
package oci
