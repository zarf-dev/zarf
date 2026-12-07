// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package signing

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/stretchr/testify/require"

	"github.com/zarf-dev/zarf/src/test/testutil"
	"github.com/zarf-dev/zarf/src/types"
)

// TestDefaultSignBlobOptions_EmptyAuthFlow guards against re-introducing a
// non-empty AuthFlow default. cosign's GetOAuthFlow treats any non-empty
// AuthFlow as an explicit override, which bypasses ambient OIDC provider
// detection (GitHub Actions, GCP, SPIFFE, etc.) entirely. Keep this empty.
func TestDefaultSignBlobOptions_EmptyAuthFlow(t *testing.T) {
	t.Parallel()
	opts := DefaultSignBlobOptions()
	require.Empty(t, opts.Fulcio.AuthFlow)
}

func TestCosignSignManifestPublishesOCIReferrer(t *testing.T) {
	ctx := testutil.TestContext(t)
	registry := testutil.SetupInMemoryRegistryDynamic(ctx, t)
	reference, err := name.ParseReference(registry + "/components/example:1.0")
	require.NoError(t, err)
	require.NoError(t, remote.Write(reference, empty.Image, remote.WithContext(ctx)))

	signOpts := DefaultSignManifestOptions()
	signOpts.Key = "./testdata/cosign.key"
	signOpts.Password = "test"
	require.NoError(t, SignManifest(ctx, reference.String(), signOpts, types.RemoteOptions{PlainHTTP: true}))

	verifyOpts := DefaultVerifyManifestOptions()
	verifyOpts.Key = "./testdata/cosign.pub"
	require.NoError(t, VerifyManifest(ctx, reference.String(), verifyOpts, types.RemoteOptions{PlainHTTP: true}))

	subject, err := remote.Head(reference, remote.WithContext(ctx))
	require.NoError(t, err)
	referrers, err := remote.Referrers(reference.Context().Digest(subject.Digest.String()), remote.WithContext(ctx))
	require.NoError(t, err)
	manifest, err := referrers.IndexManifest()
	require.NoError(t, err)
	require.Len(t, manifest.Manifests, 1)
}

func TestCosignSignManifestByDigest(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	digest, err := empty.Image.Digest()
	require.NoError(t, err)
	const repository = "components/example"
	subjectPath := "/v2/" + repository + "/manifests/" + digest.String()
	var subjectHeads atomic.Int32
	handler := registry.New(registry.WithReferrersSupport(true))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == subjectPath {
			subjectHeads.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	tag, err := name.NewTag(strings.TrimPrefix(server.URL, "http://")+"/"+repository+":1.0", name.Insecure)
	require.NoError(t, err)
	require.NoError(t, remote.Write(tag, empty.Image, remote.WithContext(ctx)))
	subject := tag.Context().Digest(digest.String())
	beforeSigning := subjectHeads.Load()

	registryOpts := types.RemoteOptions{PlainHTTP: true}
	signOpts := DefaultSignManifestOptions()
	signOpts.Key = "./testdata/cosign.key"
	signOpts.Password = "test"
	require.NoError(t, SignManifest(ctx, subject.String(), signOpts, registryOpts))
	require.LessOrEqual(t, subjectHeads.Load()-beforeSigning, int32(1), "signing by digest should avoid a separate resolution request")

	verifyOpts := DefaultVerifyManifestOptions()
	verifyOpts.Key = "./testdata/cosign.pub"
	require.NoError(t, VerifyManifest(ctx, subject.String(), verifyOpts, registryOpts))
}

// TestCosignSignVerifyRoundTrip exercises CosignSignBlobWithOptions and
// CosignVerifyBlobWithOptions for both the bundle format (cosign v3.1.1+ default)
// and the legacy .sig format.
func TestCosignSignVerifyRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := testutil.TestContext(t)

	const keyPath = "./testdata/cosign.key"
	const pubPath = "./testdata/cosign.pub"
	const password = "test"

	writeBlob := func(t *testing.T, content string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "payload.txt")
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
		return p
	}

	t.Run("bundle format: sign then verify succeeds", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "bundle round-trip payload")
		bundlePath := filepath.Join(t.TempDir(), "sig.bundle")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = password
		signOpts.BundlePath = bundlePath

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.NoError(t, err)
		require.FileExists(t, bundlePath)

		verifyOpts := DefaultVerifyBlobOptions()
		verifyOpts.Key = pubPath
		verifyOpts.BundlePath = bundlePath

		require.NoError(t, CosignVerifyBlobWithOptions(ctx, blobPath, verifyOpts))
	})

	t.Run("legacy format: sign then verify succeeds", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "legacy round-trip payload")
		sigPath := filepath.Join(t.TempDir(), "sig.sig")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = password
		signOpts.OutputSignature = sigPath
		signOpts.NewBundleFormat = false

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.NoError(t, err)
		require.FileExists(t, sigPath)

		verifyOpts := DefaultVerifyBlobOptions()
		verifyOpts.Key = pubPath
		verifyOpts.Signature = sigPath
		verifyOpts.CommonVerifyOptions.NewBundleFormat = false

		require.NoError(t, CosignVerifyBlobWithOptions(ctx, blobPath, verifyOpts))
	})

	t.Run("bundle format: tampered content fails verification", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "original content")
		bundlePath := filepath.Join(t.TempDir(), "sig.bundle")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = password
		signOpts.BundlePath = bundlePath

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(blobPath, []byte("tampered content"), 0o644))

		verifyOpts := DefaultVerifyBlobOptions()
		verifyOpts.Key = pubPath
		verifyOpts.BundlePath = bundlePath

		require.Error(t, CosignVerifyBlobWithOptions(ctx, blobPath, verifyOpts))
	})

	t.Run("legacy format: tampered content fails verification", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "original content")
		sigPath := filepath.Join(t.TempDir(), "sig.sig")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = password
		signOpts.OutputSignature = sigPath
		signOpts.NewBundleFormat = false

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(blobPath, []byte("tampered content"), 0o644))

		verifyOpts := DefaultVerifyBlobOptions()
		verifyOpts.Key = pubPath
		verifyOpts.Signature = sigPath
		verifyOpts.CommonVerifyOptions.NewBundleFormat = false

		require.Error(t, CosignVerifyBlobWithOptions(ctx, blobPath, verifyOpts))
	})

	t.Run("bundle format: wrong key fails verification", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "some content")
		bundlePath := filepath.Join(t.TempDir(), "sig.bundle")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = password
		signOpts.BundlePath = bundlePath

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.NoError(t, err)

		verifyOpts := DefaultVerifyBlobOptions()
		verifyOpts.Key = "./testdata/nonexistent.pub"
		verifyOpts.BundlePath = bundlePath

		require.Error(t, CosignVerifyBlobWithOptions(ctx, blobPath, verifyOpts))
	})

	t.Run("legacy format: wrong key fails verification", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "some content")
		sigPath := filepath.Join(t.TempDir(), "sig.sig")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = password
		signOpts.OutputSignature = sigPath
		signOpts.NewBundleFormat = false

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.NoError(t, err)

		verifyOpts := DefaultVerifyBlobOptions()
		verifyOpts.Key = "./testdata/nonexistent.pub"
		verifyOpts.Signature = sigPath
		verifyOpts.CommonVerifyOptions.NewBundleFormat = false

		require.Error(t, CosignVerifyBlobWithOptions(ctx, blobPath, verifyOpts))
	})

	t.Run("wrong password fails signing", func(t *testing.T) {
		t.Parallel()
		blobPath := writeBlob(t, "some content")

		signOpts := DefaultSignBlobOptions()
		signOpts.Key = keyPath
		signOpts.Password = "wrongpassword"
		signOpts.BundlePath = filepath.Join(t.TempDir(), "sig.bundle")

		_, err := CosignSignBlobWithOptions(ctx, blobPath, signOpts)
		require.Error(t, err)
	})
}

func writeDockerConfig(t *testing.T, config map[string]any) {
	t.Helper()
	b, err := json.Marshal(config)
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600))
	t.Setenv("DOCKER_CONFIG", dir)
}

func TestCosignManifestSigning_RegistryCredentials(t *testing.T) {
	const username = "zarf-user"
	const password = "zarf-password"

	t.Run("docker config auths", func(t *testing.T) {
		ctx := testutil.TestContext(t)
		address := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
		ref, err := name.ParseReference(address + "/components/example:1.0")
		require.NoError(t, err)
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		require.True(t, ok)
		httpTransport := defaultTransport.Clone()
		httpTransport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // test registry uses a self-signed certificate
		require.NoError(t, remote.Write(ref, empty.Image, remote.WithContext(ctx), remote.WithTransport(httpTransport), remote.WithAuth(&authn.Basic{Username: username, Password: password})))

		writeDockerConfig(t, map[string]any{
			"auths": map[string]any{
				address: map[string]any{"auth": base64.StdEncoding.EncodeToString([]byte(username + ":" + password))},
			},
		})
		signOpts := DefaultSignManifestOptions()
		signOpts.Key = "./testdata/cosign.key"
		signOpts.Password = "test"
		require.NoError(t, SignManifest(ctx, ref.String(), signOpts, types.RemoteOptions{InsecureSkipTLSVerify: true}))

		verifyOpts := DefaultVerifyManifestOptions()
		verifyOpts.Key = "./testdata/cosign.pub"
		require.NoError(t, VerifyManifest(ctx, ref.String(), verifyOpts, types.RemoteOptions{InsecureSkipTLSVerify: true}))
	})

	t.Run("docker credential helper", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("credential helper fixture is a POSIX shell script")
		}
		ctx := testutil.TestContext(t)
		address := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
		ref, err := name.ParseReference(address + "/components/example:1.0")
		require.NoError(t, err)
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		require.True(t, ok)
		httpTransport := defaultTransport.Clone()
		httpTransport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // test registry uses a self-signed certificate
		require.NoError(t, remote.Write(ref, empty.Image, remote.WithContext(ctx), remote.WithTransport(httpTransport), remote.WithAuth(&authn.Basic{Username: username, Password: password})))

		binDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(binDir, "docker-credential-zarf-test"), []byte(`#!/bin/sh
[ "$1" = "get" ] || exit 1
read -r server
printf '{"ServerURL":"%s","Username":"zarf-user","Secret":"zarf-password"}\n' "$server"
`), 0o755))
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		writeDockerConfig(t, map[string]any{
			"credHelpers": map[string]any{address: "zarf-test"},
		})
		signOpts := DefaultSignManifestOptions()
		signOpts.Key = "./testdata/cosign.key"
		signOpts.Password = "test"
		require.NoError(t, SignManifest(ctx, ref.String(), signOpts, types.RemoteOptions{InsecureSkipTLSVerify: true}))

		verifyOpts := DefaultVerifyManifestOptions()
		verifyOpts.Key = "./testdata/cosign.pub"
		require.NoError(t, VerifyManifest(ctx, ref.String(), verifyOpts, types.RemoteOptions{InsecureSkipTLSVerify: true}))
	})

	t.Run("missing credentials are rejected", func(t *testing.T) {
		ctx := testutil.TestContext(t)
		address := testutil.SetupInMemoryRegistryTLSAuth(ctx, t, username, password)
		ref, err := name.ParseReference(address + "/components/example:1.0")
		require.NoError(t, err)
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		require.True(t, ok)
		httpTransport := defaultTransport.Clone()
		httpTransport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // test registry uses a self-signed certificate
		require.NoError(t, remote.Write(ref, empty.Image, remote.WithContext(ctx), remote.WithTransport(httpTransport), remote.WithAuth(&authn.Basic{Username: username, Password: password})))

		writeDockerConfig(t, map[string]any{"auths": map[string]any{}})
		signOpts := DefaultSignManifestOptions()
		signOpts.Key = "./testdata/cosign.key"
		signOpts.Password = "test"
		err = SignManifest(ctx, ref.String(), signOpts, types.RemoteOptions{InsecureSkipTLSVerify: true})
		var terr *transport.Error
		require.ErrorAs(t, err, &terr)
		require.Equal(t, http.StatusUnauthorized, terr.StatusCode)
	})
}
