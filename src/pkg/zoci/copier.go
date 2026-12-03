// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package zoci contains functions for interacting with Zarf packages stored in OCI registries.
package zoci

import (
	"context"
	"encoding/json"
	"fmt"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/internal/ocipackage"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // Package copy shares manifest decoding with the legacy package reader.
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
)

// CopyOptions controls retries and concurrency when copying a package.
type CopyOptions struct {
	// Retries is the number of times to retry a failed copy.
	Retries int
	// OCIConcurrency limits the number of layers copied in parallel.
	OCIConcurrency int
}

// CopyPackage copies a Zarf package from one OCI repository to another.
//
// Deprecated: Open both endpoints with [NewPackageRemote] and call
// [PackageRemote.CopyFrom] on the destination.
func CopyPackage(ctx context.Context, src *Remote, dst *Remote, opts PublishOptions) error {
	source := packageRemoteFromLegacy(src)
	destination := packageRemoteFromLegacy(dst)
	srcRoot, err := source.ResolveRoot(ctx)
	if err != nil {
		return err
	}
	tag := opts.Tag
	if tag == "" {
		tag = source.ref.Selector()
	}
	return destination.copyFrom(ctx, source, srcRoot, tag, nil, CopyOptions{
		Retries:        opts.Retries,
		OCIConcurrency: opts.OCIConcurrency,
	})
}

// CopyFrom copies the source package to the destination's explicit tag.
// A configured destination OS or architecture must match the package platform.
func (r *PackageRemote) CopyFrom(ctx context.Context, src *PackageRemote, opts CopyOptions) error {
	if r.ref.Tag == "" || r.ref.Digest != "" {
		return fmt.Errorf("copy destination must specify a tag without a digest: %w", ociv2.ErrInvalidReference)
	}

	srcRoot, err := src.ResolveRoot(ctx)
	if err != nil {
		return err
	}
	manifest, err := oci.FetchAndUnmarshal[oci.Manifest](ctx, src.repository, json.Unmarshal, srcRoot)
	if err != nil {
		return fmt.Errorf("reading source package manifest: %w", err)
	}
	pkg, err := FetchPackageDefinition(ctx, &manifest, src.repository)
	if err != nil {
		return fmt.Errorf("reading source package definition: %w", err)
	}
	arch := pkg.Build.Architecture
	if arch == "" {
		arch = pkg.Metadata.Architecture
	}
	if arch == "" {
		return fmt.Errorf("source package does not declare an architecture")
	}
	platform := ocipackage.PlatformForArch(arch)
	if (r.platform.OS != "" && r.platform.OS != platform.OS) ||
		(r.platform.Architecture != "" && r.platform.Architecture != platform.Architecture) {
		return fmt.Errorf("copy destination platform %s/%s does not match source package platform %s/%s",
			r.platform.OS, r.platform.Architecture, platform.OS, platform.Architecture)
	}
	return r.copyFrom(ctx, src, srcRoot, r.ref.Tag, &platform, opts)
}

func (r *PackageRemote) copyFrom(ctx context.Context, src *PackageRemote, srcRoot ocispec.Descriptor, tag string, platform *ocispec.Platform, opts CopyOptions) error {
	if opts.OCIConcurrency <= 0 {
		opts.OCIConcurrency = DefaultConcurrency
	}
	l := logger.From(ctx)
	err := Retry(ctx, opts.Retries, func() error {
		l.Info("copying package", "src", src.ref.String(), "dst", r.ref.String(), "ref", srcRoot.Digest.String())

		publishedDesc, err := r.repository.CopyByDigest(ctx, src.repository, srcRoot.Digest, opts.OCIConcurrency, r.log)
		if err != nil {
			return err
		}
		return r.updateIndex(ctx, tag, platform, publishedDesc)
	})
	if err != nil {
		return fmt.Errorf("copy failed after retries: %w", err)
	}

	l.Info("package copied successfully",
		"source", src.ref.String(),
		"destination", r.ref.String(),
		"tag", tag,
	)
	return nil
}
