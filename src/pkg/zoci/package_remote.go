// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"log/slog"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci"
	"github.com/zarf-dev/zarf/src/pkg/oci/credentials"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/types"
)

// PackageRemoteOptions configures the connection to a package registry.
type PackageRemoteOptions struct {
	types.RemoteOptions
	// CredentialProvider supplies registry credentials. If nil, Zarf uses the
	// Docker credential store.
	CredentialProvider credentials.Provider
	// RegistryTLS supplies trust roots and a client identity for this registry's HTTPS origin.
	// When set, the registry is always accessed over HTTPS.
	RegistryTLS *pki.GeneratedPKI
}

// PackageRemote is an OCI endpoint for publishing and copying Zarf packages.
type PackageRemote struct {
	repository *ocitransport.Repository
	ref        oci.Reference
	platform   ocispec.Platform
	log        *slog.Logger
	legacy     *oci.OrasRemote
}

// NewPackageRemote configures a package endpoint with the provided options.
func NewPackageRemote(ctx context.Context, ref oci.Reference, platform ocispec.Platform, options PackageRemoteOptions) (*PackageRemote, error) {
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	repo, err := ocitransport.NewRepository(ctx, ref.Registry, ref.Repository, ocitransport.RepositoryOptions{
		RemoteOptions:      options.RemoteOptions,
		RegistryTLS:        options.RegistryTLS,
		UserAgent:          "zarf/" + config.CLIVersion,
		CredentialProvider: options.CredentialProvider,
	})
	if err != nil {
		return nil, err
	}
	ref.Registry = ocitransport.RegistryHost(ref.Registry)
	return &PackageRemote{repository: repo, ref: ref, platform: platform, log: logger.From(ctx)}, nil
}

// ResolveRoot resolves the selected package manifest, using the configured
// platform when the reference points to an index.
// If the index has no matching platform, the error matches [oci.ErrPlatformNotFound].
func (r *PackageRemote) ResolveRoot(ctx context.Context) (ocispec.Descriptor, error) {
	if r.legacy != nil {
		return r.legacy.ResolveRoot(ctx)
	}
	return r.repository.Resolve(ctx, r.ref.GetReference(), &r.platform)
}

func (r *PackageRemote) updateIndex(ctx context.Context, tag string, platform *ocispec.Platform, desc ocispec.Descriptor) error {
	if r.legacy != nil {
		return r.legacy.UpdateIndex(ctx, tag, desc)
	}
	return ocipackage.UpdateIndex(ctx, r.repository, tag, platform, desc)
}

func packageRemoteFromLegacy(remote *Remote) *PackageRemote {
	repo := remote.Repo() //nolint:staticcheck // Reuse the caller-configured repository when adapting a legacy remote.
	return &PackageRemote{
		repository: ocitransport.WrapRepository(repo),
		ref:        remote.Reference(),
		log:        remote.Log(),
		legacy:     remote.OrasRemote,
	}
}
