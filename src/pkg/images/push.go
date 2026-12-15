// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package images provides functions for building and pushing images.
package images

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry"
	orasRemote "oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"

	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/ocischeme"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/transform"
)

const (
	defaultComponentPushAttempts = 3
	imagePushAttempts            = 2
)

var imagePushOperation = logger.Operation{Name: "push", Scope: "images", Message: "push images"}

// PushOptions is the configuration for pushing images.
type PushOptions struct {
	OCIConcurrency        int
	NoChecksum            bool
	Retries               int
	PlainHTTP             bool
	InsecureSkipTLSVerify bool
	Cluster               *cluster.Cluster
	ResponseHeaderTimeout time.Duration
}

// Push pushes images to a registry.
func Push(ctx context.Context, imageList []transform.Image, sourceDirectory string, registryInfo state.RegistryInfo, cfg PushOptions) (err error) {
	if len(imageList) == 0 {
		return fmt.Errorf("image list cannot be empty")
	}
	if sourceDirectory == "" {
		return fmt.Errorf("source directory cannot be empty")
	}
	if registryInfo.Address == "" {
		return fmt.Errorf("registry address must be specified")
	}
	if registryInfo.ShouldUseMTLS() && cfg.Cluster == nil {
		return fmt.Errorf("registry uses Zarf-managed mTLS, but no cluster is available to obtain its client certificate")
	}
	if cfg.Retries < 1 {
		cfg.Retries = defaultComponentPushAttempts
	}
	if cfg.ResponseHeaderTimeout <= 0 {
		cfg.ResponseHeaderTimeout = 10 * time.Second
	}
	refs := make([]string, 0, len(imageList))
	toPush := make(map[string]struct{}, len(imageList))
	for _, img := range imageList {
		if _, seen := toPush[img.Reference]; seen {
			continue
		}
		toPush[img.Reference] = struct{}{}
		refs = append(refs, img.Reference)
	}
	start := time.Now()
	l := logger.NewScope(ctx, imagePushOperation)
	ctx = l.Context()
	l.Info(imagePushOperation.Message, logger.Event(logger.Started), logger.Int("count", len(refs)))
	defer func() { err = l.WrapErr(err) }()

	src, err := oci.NewWithContext(ctx, sourceDirectory)
	if err != nil {
		return fmt.Errorf("failed to instantiate oci directory: %w", err)
	}

	err = retry.Do(func() error {
		// reset concurrency to user-provided value on each component retry
		ociConcurrency := cfg.OCIConcurrency
		var registryRef registry.Reference
		// Include tunnel connection in retry loop in case the port forward breaks, for example, a registry pod could spin down / restart
		var tunnel *cluster.Tunnel
		if cfg.Cluster != nil {
			var err error
			var registryURL string
			registryURL, tunnel, err = cfg.Cluster.ConnectToZarfRegistryEndpoint(ctx, registryInfo)
			if err != nil {
				return err
			}
			registryRef, err = parseRegistryReference(registryURL)
			if err != nil {
				return fmt.Errorf("failed to get reference from registry from internal registry: %w", err)
			}
			if tunnel != nil {
				defer tunnel.Close()
			}
		} else {
			registryRef, err = parseRegistryReference(registryInfo.Address)
			if err != nil {
				return fmt.Errorf("failed to get reference from registry address: %w", err)
			}
		}

		var transport http.RoundTripper
		var certs pki.GeneratedPKI
		usingMTLS := registryInfo.ShouldUseMTLS()
		if usingMTLS {
			certs, err = cfg.Cluster.GetRegistryClientMTLSCert(ctx)
			if err != nil {
				return err
			}
			transport, err = pki.TransportWithKey(certs)
			if err != nil {
				return err
			}
		} else {
			transport, err = orasTransport(cfg.InsecureSkipTLSVerify, cfg.ResponseHeaderTimeout)
			if err != nil {
				return err
			}
		}

		client := &auth.Client{
			Client: &http.Client{
				Transport: transport,
			},
			Cache: auth.NewCache(),
			Credential: auth.StaticCredential(registryRef.Host(), auth.Credential{
				Username: registryInfo.PushUsername,
				Password: registryInfo.PushPassword,
			}),
		}

		// Negotiate only when the registry's scheme isn't already known, since the
		// negotiation itself is a probe over the same tunnel the real push depends on.
		// Reuse the same transport the real push will use, but stripped of any retry
		// wrapper: probing must stay fast, not retry with backoff on every failure.
		var plainHTTP bool
		plainHTTP, err = registryInfo.ResolvePlainHTTP(ctx, registryRef.Host(), cfg.PlainHTTP, ocischeme.ProbeOptions{InsecureSkipTLSVerify: cfg.InsecureSkipTLSVerify, Transport: unwrapRetryTransport(transport)})
		if err != nil {
			return err
		}

		pushImage := func(pushCtx context.Context, srcName, dstName string) error {
			remoteRepo := &orasRemote.Repository{
				PlainHTTP: plainHTTP,
				Client:    client,
			}
			remoteRepo.Reference, err = registry.ParseReference(dstName)
			if err != nil {
				return fmt.Errorf("failed to parse ref %s: %w", dstName, err)
			}
			if tunnel != nil {
				return tunnel.Wrap(func() error {
					return copyImage(pushCtx, src, remoteRepo, srcName, dstName, ociConcurrency)
				})
			}
			return copyImage(pushCtx, src, remoteRepo, srcName, dstName, ociConcurrency)
		}
		pushed := []string{}
		// Delete the images that were already successfully pushed so that they aren't attempted on the next retry
		defer func() {
			for _, refInfo := range pushed {
				delete(toPush, refInfo)
			}
		}()
		for index, img := range refs {
			if _, pending := toPush[img]; !pending {
				continue
			}
			pushCtx := logger.With(ctx, logger.String("image", img))
			logger.From(pushCtx).Info(imagePushOperation.Message, logger.Event(logger.Progress),
				logger.String("progress", fmt.Sprintf("%d/%d", index+1, len(refs))))
			// If this is not a no checksum image push it for use with the Zarf agent
			if !cfg.NoChecksum {
				offlineNameCRC, err := transform.ImageTransformHost(registryRef.String(), img)
				if err != nil {
					return logger.WrapErr(pushCtx, err)
				}

				err = retry.Do(
					func() error { return pushImage(pushCtx, img, offlineNameCRC) },
					retry.OnRetry(func(attempt uint, err error) {
						if attempt == imagePushAttempts-1 {
							return
						}
						ociConcurrency = 1
						l.Warn("retrying image push", logger.Err(err), logger.Int("concurrency", ociConcurrency))
					}),
					retry.Context(ctx),
					retry.Attempts(imagePushAttempts),
					retry.Delay(500*time.Millisecond),
					retry.LastErrorOnly(true),
				)
				if err != nil {
					return logger.WrapErr(pushCtx, err)
				}
			}

			// To allow for other non-zarf workloads to easily see the images upload a non-checksum version
			// (this may result in collisions but this is acceptable for this use case)
			offlineName, err := transform.ImageTransformHostWithoutChecksum(registryRef.String(), img)
			if err != nil {
				return logger.WrapErr(pushCtx, err)
			}

			err = retry.Do(
				func() error { return pushImage(pushCtx, img, offlineName) },
				retry.OnRetry(func(attempt uint, err error) {
					if attempt == imagePushAttempts-1 {
						return
					}
					ociConcurrency = 1
					l.Warn("retrying image push", logger.Err(err), logger.Int("concurrency", ociConcurrency))
				}),
				retry.Context(ctx),
				retry.Attempts(imagePushAttempts),
				retry.Delay(500*time.Millisecond),
				retry.LastErrorOnly(true),
			)
			if err != nil {
				return logger.WrapErr(pushCtx, err)
			}

			pushed = append(pushed, img)
			logger.From(pushCtx).Debug("image pushed")
		}
		return nil
	}, retry.Context(ctx), retry.Attempts(uint(cfg.Retries)), retry.Delay(500*time.Millisecond), retry.LastErrorOnly(true), retry.OnRetry(func(attempt uint, err error) {
		if attempt == uint(cfg.Retries)-1 {
			return
		}
		// S3-backed registries may take longer to finalize an upload and respond.
		cfg.ResponseHeaderTimeout = 60 * time.Second
		l.Warn("retrying component image(s) push", logger.Err(err), logger.Any("responseTimeout", cfg.ResponseHeaderTimeout))
	}))
	if err != nil {
		return err
	}
	l.Info(imagePushOperation.Message, logger.Event(logger.Completed), logger.Int("count", len(refs)), logger.Duration(time.Since(start)))
	return nil
}

func copyImage(ctx context.Context, src *oci.Store, remote oras.Target, srcName string, dstName string, concurrency int) error {
	fetchOpts := oras.DefaultFetchBytesOptions
	desc, b, err := oras.FetchBytes(ctx, src, srcName, fetchOpts)
	if err != nil {
		return fmt.Errorf("failed to resolve image: %s: %w", srcName, err)
	}

	var size int64
	switch {
	case IsIndex(desc.MediaType):
		size, _, err = inspectIndex(ctx, src, desc, b)
		if err != nil {
			return fmt.Errorf("failed to inspect index %s: %w", srcName, err)
		}
	case IsManifest(desc.MediaType):
		size, err = getSizeOfManifest(desc, b)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("expected OCI manifest or index got %s", desc.MediaType)
	}

	copyOpts := oras.DefaultCopyOptions
	copyOpts.Concurrency = concurrency

	l := logger.From(ctx)
	trackedRemote := NewTrackedTarget(remote, size, transferReport(l, func(percent, remaining string) {
		l.Info(imagePushOperation.Message, logger.Event(logger.Progress),
			logger.String("complete", percent), logger.String("bytesRemaining", remaining))
	}))
	trackedRemote.StartReporting(ctx)
	defer trackedRemote.StopReporting()
	_, err = oras.Copy(ctx, src, srcName, trackedRemote.CopyTarget(), dstName, copyOpts)
	if err != nil {
		return fmt.Errorf("failed to push image %s: %w", srcName, err)
	}
	return nil
}

// parse registry reference returns a registry.Reference with only the host if the registry URL only contains a host
// otherwise calls registry.ParseReference()
func parseRegistryReference(registryURL string) (registry.Reference, error) {
	parts := strings.SplitN(registryURL, "/", 2)
	if len(parts) == 1 {
		return registry.Reference{
			Registry: registryURL,
		}, nil
	}
	return registry.ParseReference(registryURL)
}
