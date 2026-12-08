// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package ociv2 provides Zarf's OCI registry client and descriptor helpers using ORAS Go v3.
//
// Use [NewOrasRemote] to configure registry access, [WithCacheDir] to cache blobs
// on disk, and [WithRetryPolicy] to enable resumable blob reads.
// Use [github.com/zarf-dev/zarf/src/pkg/oci/ref.Parse] to parse a reference before
// constructing a remote. The remote uses the configured platform to resolve manifests from an index.
//
// When migrating from the oci package, use [OrasRemote.Reference] for the
// artifact's tag or digest and [OrasRemote.Repo] for ORAS repository operations.
// Credential providers receive the registry and repository path through an ORAS
// properties.Resource. For Docker Hub, the registry is docker.io.
//
// Zarf package and component publishing APIs use [github.com/zarf-dev/zarf/src/pkg/oci/ref.Reference].
// When migrating from an ORAS v2 registry.Reference, parse the reference or set
// Tag and Digest explicitly.
package ociv2
