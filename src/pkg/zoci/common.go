// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/pkg/oci/ref"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/types"
)

// LayerSelection controls optional OCI package layers to retrieve.
// Metadata layers are always retrieved; a zero-value selection retrieves metadata only.
type LayerSelection struct {
	// RequestedComponents scopes component and image layers.
	// A nil slice selects every package component; a non-nil empty slice selects none.
	RequestedComponents []api.Component
	// IncludeComponents retrieves component archive layers in the requested scope.
	IncludeComponents bool
	// IncludeImages retrieves image layers referenced by components in the requested scope.
	IncludeImages bool
	// SBOMs selects SBOM resources; nil skips SBOM layers.
	SBOMs *SBOMSelection
	// Attachments selects attachment resources; nil skips attachment layers.
	Attachments *AttachmentSelection
}

// SBOMSelection specifies which checksum-declared SBOM resources to retrieve.
// Keys are exact component names or image references. A key selects every matching resource.
// An empty key set selects every declared SBOM.
type SBOMSelection struct {
	Keys []string
}

// AttachmentSelection specifies which declared attachment resources to retrieve.
// An empty key set selects every declared attachment.
type AttachmentSelection struct {
	Keys []string
}

// AllLayerSelection returns a selection for every package resource.
func AllLayerSelection() LayerSelection {
	return LayerSelection{
		IncludeComponents: true,
		IncludeImages:     true,
		SBOMs:             &SBOMSelection{},
		Attachments:       &AttachmentSelection{},
	}
}

const (
	// DefaultConcurrency is the default concurrency used for operations.
	DefaultConcurrency = ociv2.DefaultConcurrency
	// DefaultRetries is the default number of retries for operations.
	DefaultRetries = 1
	// ImageCacheDirectory is the directory within the Zarf cache containing OCI blobs.
	ImageCacheDirectory = "images"
	// MultiOS is the OCI platform OS value used for Zarf packages.
	MultiOS = "multi"
)

const (
	defaultDelayTime    = 500 * time.Millisecond
	defaultMaxDelayTime = 8 * time.Second
)

// PublishOptions contains options for the publish operation
type PublishOptions struct {
	// Retries is the number of times to retry a failed operation
	Retries int
	// OCIConcurrency configures the amount of layers to push in parallel
	OCIConcurrency int
	// Tag allows for overriding the destination reference
	Tag string
}

// RemoteClientOptionsV2 configures Zarf's OCI remote client.
type RemoteClientOptionsV2 struct {
	// CachePath stores OCI layers locally when non-empty.
	CachePath string
	// CredentialFunc supplies registry credentials.
	// If nil, the Docker credential store is used instead.
	CredentialFunc credentials.CredentialFunc
	// Transport configures HTTP transport behavior such as proxies and mTLS.
	// It is cloned before use and is never modified.
	Transport *http.Transport
	types.RemoteOptions
	// RegistryTLS supplies trust roots and a client identity for this registry's HTTPS origin.
	// When set, the registry is always accessed over HTTPS.
	RegistryTLS *pki.GeneratedPKI
}

// RemoteV2 provides Zarf package operations on an ORAS v3 remote.
type RemoteV2 struct {
	*ociv2.Remote
}

// NewRemoteV2 returns an ORAS remote repository configured with Zarf's
// cache, credential, and transport options.
func NewRemoteV2(ctx context.Context, ref ref.Reference, platform ocispec.Platform, options RemoteClientOptionsV2) (*RemoteV2, error) {
	modifiers := []ociv2.Modifier{
		ociv2.WithUserAgent("zarf/" + config.CLIVersion),
		ociv2.WithInsecureSkipVerify(options.InsecureSkipTLSVerify),
		ociv2.WithRegistryTLS(options.RegistryTLS),
	}
	if options.CredentialFunc != nil {
		modifiers = append(modifiers, ociv2.WithCredentialFunc(options.CredentialFunc))
	}
	if options.Transport != nil {
		modifiers = append(modifiers, ociv2.WithTransport(options.Transport))
	}
	if options.CachePath != "" {
		modifiers = append(modifiers, ociv2.WithCacheDir(filepath.Join(options.CachePath, ImageCacheDirectory)))
	}

	orasRemote, err := ociv2.NewOrasRemote(ctx, ref, platform, modifiers...)
	if err != nil {
		return nil, err
	}
	remote := &RemoteV2{orasRemote}

	// Negotiate only for registries without explicit TLS settings and after normalizing the registry name.
	if options.PlainHTTP && options.RegistryTLS == nil {
		probeOptions := ocischeme.ProbeOptions{
			InsecureSkipTLSVerify: options.InsecureSkipTLSVerify,
		}
		if options.Transport != nil {
			probeOptions.Transport = transportForProbe(options.Transport, options.InsecureSkipTLSVerify)
		}
		plainHTTP, err := ocischeme.From(ctx).UsePlainHTTP(ctx, remote.Reference().Host(), probeOptions)
		if err != nil {
			return nil, fmt.Errorf("could not resolve registry transport: %w", err)
		}
		remote.Repo().Registry.PlainHTTP = plainHTTP
	}

	return remote, nil
}

// transportForProbe returns a copy of transport with the same TLS verification
// setting that ociv2.WithInsecureSkipVerify applies to the remote client.
func transportForProbe(transport *http.Transport, insecureSkipTLSVerify bool) *http.Transport {
	if transport == nil {
		return nil
	}
	probeTransport := transport.Clone()
	if probeTransport.TLSClientConfig == nil {
		probeTransport.TLSClientConfig = &tls.Config{}
	} else {
		probeTransport.TLSClientConfig = probeTransport.TLSClientConfig.Clone()
	}
	probeTransport.TLSClientConfig.InsecureSkipVerify = insecureSkipTLSVerify //nolint:gosec // Controlled by --insecure-skip-tls-verify.
	return probeTransport
}

// PlatformForArch returns the OCI platform for a Zarf package architecture.
func PlatformForArch(arch string) ocispec.Platform {
	return ocispec.Platform{
		OS:           MultiOS,
		Architecture: arch,
	}
}

// PlatformForSkeleton sets the target architecture for the remote to skeleton
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
func PlatformForSkeleton() ocispec.Platform {
	return PlatformForArch(v1alpha1.SkeletonArch)
}
