// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/internal/ocitransport"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2"
	"github.com/zarf-dev/zarf/src/pkg/oci/v2/credentials"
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
	// CachePath is the base directory for the shared OCI blob cache.
	CachePath string
	// Transport supplies HTTP transport settings such as a proxy.
	Transport *http.Transport
}

// PackageRemote is an OCI endpoint for transferring Zarf packages.
type PackageRemote struct {
	repository *ocitransport.Repository
	ref        oci.Reference
	platform   ocispec.Platform
	log        *slog.Logger
}

// NewPackageRemote configures a package endpoint with the provided options.
func NewPackageRemote(ctx context.Context, ref oci.Reference, platform ocispec.Platform, options PackageRemoteOptions) (*PackageRemote, error) {
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	var cacheDir string
	if options.CachePath != "" {
		cacheDir = filepath.Join(options.CachePath, ImageCacheDirectory)
	}
	repo, err := ocitransport.NewRepository(ctx, ref.Registry, ref.Repository, ocitransport.RepositoryOptions{
		RemoteOptions:      options.RemoteOptions,
		RegistryTLS:        options.RegistryTLS,
		UserAgent:          "zarf/" + config.CLIVersion,
		CredentialProvider: options.CredentialProvider,
		CacheDir:           cacheDir,
		Transport:          options.Transport,
	})
	if err != nil {
		return nil, err
	}
	ref.Registry = ocitransport.RegistryHost(ref.Registry)
	return &PackageRemote{repository: repo, ref: ref, platform: platform, log: logger.From(ctx)}, nil
}

// Fetch opens content identified by desc and verifies it when read to EOF.
// The caller must close the reader.
func (r *PackageRemote) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	return r.repository.FetchVerified(ctx, desc)
}

// FetchManifest reads and verifies the package manifest identified by desc.
func (r *PackageRemote) FetchManifest(ctx context.Context, desc ocispec.Descriptor) (*ocispec.Manifest, error) {
	manifest, err := ocitransport.FetchJSON[ocispec.Manifest](ctx, r.repository, desc)
	if err != nil {
		return nil, err
	}
	return &manifest, nil
}

// FetchPackageDefinition resolves the package and reads its verified definition.
func (r *PackageRemote) FetchPackageDefinition(ctx context.Context) (api.Package, error) {
	desc, err := r.ResolveRoot(ctx)
	if err != nil {
		return api.Package{}, err
	}
	manifest, err := r.FetchManifest(ctx, desc)
	if err != nil {
		return api.Package{}, err
	}
	return FetchPackageDefinition(ctx, manifest, r.repository)
}

// ResolveRoot resolves the selected package manifest, using the configured
// platform when the reference points to an index.
// If the index has no matching platform, the error matches [oci.ErrPlatformNotFound].
func (r *PackageRemote) ResolveRoot(ctx context.Context) (ocispec.Descriptor, error) {
	return r.repository.Resolve(ctx, r.ref.Selector(), &r.platform)
}

func packageRemoteFromLegacy(remote *Remote) *PackageRemote {
	repo := remote.Repo()
	tag, digest := ocitransport.SplitLegacySelector(repo.Reference.Reference)
	return &PackageRemote{
		repository: ocitransport.WrapRepository(repo),
		ref:        oci.Reference{Registry: repo.Reference.Registry, Repository: repo.Reference.Repository, Tag: tag, Digest: digest},
		log:        remote.Log(),
	}
}
