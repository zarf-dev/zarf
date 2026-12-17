// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package zoci_test

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // Exercise the legacy OCI types exposed by this package.
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci"
	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2/registry"
)

//nolint:staticcheck // Exercise the exact pre-migration SDK entry points.
func TestLegacySDKPublishesAndPullsPackage(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)
	address := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	remoteOpts := types.RemoteOptions{PlainHTTP: true}
	pkgPath := filepath.Join("..", "packager", "testdata", "load-package", "compressed", "zarf-package-test-amd64-0.0.1.tar.zst")
	pkg, err := layout.LoadFromTar(ctx, pkgPath, layout.PackageLayoutOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pkg.Cleanup()) })

	original, err := pkg.Manifest()
	require.NoError(t, err)
	ref, err := packager.PublishPackage(ctx, pkg, registry.Reference{Registry: address, Reference: "ignored"}, packager.PublishPackageOptions{RemoteOptions: remoteOpts})
	require.NoError(t, err)
	require.Equal(t, pkg.Definition().Metadata.Name, ref.Repository)
	require.Equal(t, pkg.Definition().Metadata.Version, ref.Reference)

	platform := oci.PlatformForArch("amd64")
	source, err := zoci.NewRemote(ctx, ref.String(), platform, zoci.RemoteClientOptions{RemoteOptions: remoteOpts})
	require.NoError(t, err)
	snapshot, err := source.FetchRoot(ctx)
	require.NoError(t, err)
	require.Equal(t, original, snapshot)
	require.Equal(t, ref.Reference, source.Repo().Reference.Reference)

	var remoteLogs bytes.Buffer
	remoteCtx := logger.WithContext(ctx, slog.New(slog.NewTextHandler(&remoteLogs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	destination, err := zoci.NewRemote(remoteCtx, address+"/mirror/"+ref.Repository+":"+ref.Reference, platform, zoci.RemoteClientOptions{RemoteOptions: remoteOpts})
	require.NoError(t, err)
	require.NoError(t, zoci.CopyPackage(ctx, source, destination, zoci.PublishOptions{Retries: 1}))

	definition, err := zoci.FetchZarfYAML(ctx, snapshot, destination)
	require.NoError(t, err)
	require.Equal(t, pkg.Definition().Metadata.Name, definition.Metadata.Name)
	layers, err := zoci.AssembleLayers(ctx, snapshot, destination, zoci.AllLayerSelection())
	require.NoError(t, err)

	dir := t.TempDir()
	remoteLogs.Reset()
	var pullLogs bytes.Buffer
	pullCtx := logger.WithContext(ctx, slog.New(slog.NewTextHandler(&pullLogs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	_, err = destination.PullPackage(pullCtx, dir, 2, layers...)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, layout.ZarfYAML))
	require.Contains(t, pullLogs.String(), `msg="pulling package"`)
	require.Contains(t, remoteLogs.String(), "operation successful")
	require.Contains(t, remoteLogs.String(), "finished pulling package layers")
}
