// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package packager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/avast/retry-go/v4"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/internal/dns"
	"github.com/zarf-dev/zarf/src/internal/git"
	"github.com/zarf-dev/zarf/src/internal/gitea"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/images"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/types"
)

var repositoryPush = logger.Operation{Name: "push", Scope: "repository", Message: "push repository"}

// ImagePushOptions are optional parameters to push images in a zarf package to a registry
type ImagePushOptions struct {
	Cluster         *cluster.Cluster
	NoImageChecksum bool
	Retries         int
	OCIConcurrency  int
	types.RemoteOptions
}

// PushImagesToRegistry pushes images in the package layout to the specified registry
func PushImagesToRegistry(ctx context.Context, pkgLayout *layout.PackageLayout, registryInfo state.RegistryInfo, opts ImagePushOptions) error {
	if pkgLayout == nil {
		return fmt.Errorf("package layout is required")
	}
	if registryInfo.Address == "" {
		return fmt.Errorf("registry address must be specified")
	}
	if opts.Retries == 0 {
		opts.Retries = config.ZarfDefaultRetries
	}
	refs := []transform.Image{}
	for _, component := range pkgLayout.Definition().Components {
		for _, img := range component.GetImages() {
			ref, err := transform.ParseImageRef(img)
			if err != nil {
				return fmt.Errorf("failed to create ref for image %s: %w", img, err)
			}
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	pushOpts := images.PushOptions{
		OCIConcurrency:        opts.OCIConcurrency,
		PlainHTTP:             opts.PlainHTTP,
		NoChecksum:            opts.NoImageChecksum,
		Retries:               opts.Retries,
		InsecureSkipTLSVerify: opts.InsecureSkipTLSVerify,
		Cluster:               opts.Cluster,
	}
	err := images.Push(ctx, refs, pkgLayout.GetImageDirPath(), registryInfo, pushOpts)
	if err != nil {
		return fmt.Errorf("failed to push images: %w", err)
	}
	return nil
}

// RepoPushOptions are optional parameters to push repos in a zarf package to a Git server
type RepoPushOptions struct {
	Cluster *cluster.Cluster
	Retries int
}

// PushReposToRepository pushes Git repositories in the package layout to the Git server
func PushReposToRepository(ctx context.Context, pkgLayout *layout.PackageLayout, gitInfo state.GitServerInfo, opts RepoPushOptions) error {
	if pkgLayout == nil {
		return fmt.Errorf("package layout is required")
	}
	if opts.Retries == 0 {
		opts.Retries = config.ZarfDefaultRetries
	}
	if gitInfo.Address == "" {
		return fmt.Errorf("git server address must be specified")
	}
	for _, component := range pkgLayout.Definition().Components {
		err := pushComponentReposToRegistry(ctx, component, pkgLayout, gitInfo, opts.Cluster, opts.Retries)
		if err != nil {
			return err
		}
	}
	return nil
}

func pushComponentReposToRegistry(ctx context.Context, component api.Component,
	pkgLayout *layout.PackageLayout, gitInfo state.GitServerInfo, c *cluster.Cluster, retries int) (err error) {
	for _, repo := range component.Repositories {
		tmpDir, err := utils.MakeTempDir(config.CommonOptions.TempDirectory)
		if err != nil {
			return err
		}
		defer func() {
			err = errors.Join(err, os.RemoveAll(tmpDir))
		}()
		reposPath, err := pkgLayout.GetComponentDir(ctx, tmpDir, component.Name, layout.RepoComponentDir)
		if err != nil {
			return err
		}
		repository, err := git.Open(reposPath, repo)
		if err != nil {
			return err
		}
		start := time.Now()
		l := logger.NewScope(ctx, repositoryPush, "repo", repo.URL, "server", gitInfo.Address)
		repoCtx := l.Context()
		l.Info(repositoryPush.Message, logger.Event(logger.Started))
		err = retry.Do(func() error {
			if !dns.IsServiceURL(gitInfo.Address) {
				l.Debug("pushing repository to server", "repo", repo.URL, "server", gitInfo.Address)
				err = repository.Push(repoCtx, gitInfo.Address, gitInfo.PushUsername, gitInfo.PushPassword)
				if err != nil {
					return err
				}
				return nil
			}

			if c == nil {
				return retry.Unrecoverable(errors.New("cannot push to internal Git server when cluster is nil"))
			}
			namespace, name, port, err := dns.ParseServiceURL(gitInfo.Address)
			if err != nil {
				return retry.Unrecoverable(err)
			}
			tunnel, err := c.NewTunnel(namespace, cluster.SvcResource, name, "", 0, port)
			if err != nil {
				return err
			}
			_, err = tunnel.Connect(repoCtx)
			if err != nil {
				return err
			}
			defer tunnel.Close()
			// tunnel is create with the default listenAddress - there will only be one endpoint until otherwise supported
			endpoints := tunnel.HTTPEndpoints()
			if len(endpoints) == 0 {
				return errors.New("no tunnel endpoints found")
			}
			giteaClient, err := gitea.NewClient(endpoints[0], gitInfo.PushUsername, gitInfo.PushPassword)
			if err != nil {
				return err
			}
			return tunnel.Wrap(func() error {
				l.Debug("pushing repository to server", "repo", repo.URL, "server", endpoints[0])
				err = repository.Push(repoCtx, endpoints[0], gitInfo.PushUsername, gitInfo.PushPassword)
				if err != nil {
					return err
				}
				// Add the read-only user to this repo
				// TODO: This should not be done here. Or the function name should be changed.
				repoName, err := transform.GitURLtoRepoName(repo.URL)
				if err != nil {
					return retry.Unrecoverable(err)
				}
				err = giteaClient.AddReadOnlyUserToRepository(repoCtx, repoName, gitInfo.PullUsername)
				if err != nil {
					return fmt.Errorf("unable to add the read only user to the repo %s: %w", repoName, err)
				}
				return nil
			})
		}, retry.Context(repoCtx), retry.Attempts(uint(retries)), retry.Delay(500*time.Millisecond))
		if err != nil {
			return l.WrapErr(fmt.Errorf("unable to push repo %s to the Git Server: %w", repo.URL, err))
		}
		l.Info(repositoryPush.Message, logger.Event(logger.Completed), logger.Duration(time.Since(start)))
	}
	return nil
}
