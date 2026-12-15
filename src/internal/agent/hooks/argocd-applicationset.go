// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package hooks contains the mutation hooks for the Zarf agent.
package hooks

import (
	"context"
	"fmt"

	"github.com/zarf-dev/zarf/src/internal/agent/operations"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/state"
	v1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ApplicationSet is a definition of an ArgoCD ApplicationSet resource.
// The ArgoCD ApplicationSet structs in this file have been partially copied from upstream.
//
// https://github.com/argoproj/argo-cd/blob/v2.11.0/pkg/apis/application/v1alpha1/applicationset_types.go
//
// There were errors encountered when trying to import argocd as a Go package.
//
// For more information: https://argo-cd.readthedocs.io/en/stable/user-guide/import/
type ApplicationSet struct {
	Spec              ApplicationSetSpec `json:"spec"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
}

// ApplicationSetSpec represents a class of application set state.
type ApplicationSetSpec struct {
	Generators []ApplicationSetGenerator `json:"generators,omitempty"`
	Template   *ApplicationSetTemplate   `json:"template,omitempty"`
}

// ApplicationSetTemplate is the Application template rendered by an ApplicationSet.
type ApplicationSetTemplate struct {
	Spec ApplicationSpec `json:"spec"`
}

// ApplicationSetGenerator represents a generator at the top level of an ApplicationSet.
type ApplicationSetGenerator struct {
	Git *GitGenerator `json:"git,omitempty"`
}

// GitGenerator represents a class of git generator.
type GitGenerator struct {
	RepoURL string `json:"repoURL"`
}

// NewApplicationSetMutationHook creates a new instance of the ArgoCD ApplicationSet mutation hook.
func NewApplicationSetMutationHook(c *cluster.Cluster, mode state.MutationPolicy) operations.Hook {
	admit := withMutationGuard(c, mode, func(ctx context.Context, r *v1.AdmissionRequest, appSet *ApplicationSet) (*operations.Result, error) {
		return mutateApplicationSet(ctx, r, c, appSet)
	})
	return operations.Hook{Create: admit, Update: admit}
}

// mutateApplicationSet mutates the git repository urls to point to the repository URL defined in the ZarfState.
func mutateApplicationSet(ctx context.Context, r *v1.AdmissionRequest, c *cluster.Cluster, appSet *ApplicationSet) (*operations.Result, error) {
	l := logger.From(ctx)

	s, err := c.LoadState(ctx)
	if err != nil {
		return nil, err
	}

	var urls []string
	for _, generator := range appSet.Spec.Generators {
		if generator.Git != nil && generator.Git.RepoURL != "" {
			urls = append(urls, generator.Git.RepoURL)
		}
	}
	if appSet.Spec.Template != nil {
		spec := appSet.Spec.Template.Spec
		if spec.Source != nil && spec.Source.RepoURL != "" {
			urls = append(urls, spec.Source.RepoURL)
		}
		for _, source := range spec.Sources {
			if source.RepoURL != "" {
				urls = append(urls, source.RepoURL)
			}
		}
	}
	requiresGit, requiresRegistry := classifyURLSchemes(urls)

	if !anyZarfServiceUsable(requiresGit, requiresRegistry, s) {
		l.Debug("no Zarf services configured for source URL schemes, skipping ArgoCD ApplicationSet mutation")
		return &operations.Result{Allowed: true}, nil
	}

	// Get the registry service info if this is a NodePort service to use the internal kube-dns
	registryAddress, clusterIP, err := c.GetServiceInfoFromRegistryAddress(ctx, s.RegistryInfo)
	if err != nil {
		return nil, err
	}

	l.Info("mutating the ArgoCD ApplicationSet",
		"name", appSet.Name,
		"operation", r.Operation,
		"gitServer", s.GitServer.Address,
		"registry", registryAddress)

	patches := make([]operations.PatchOperation, 0)

	for genIdx, generator := range appSet.Spec.Generators {
		if generator.Git != nil && generator.Git.RepoURL != "" {
			patchedURL, err := getPatchedRepoURL(ctx, generator.Git.RepoURL, registryAddress, clusterIP, s.GitServer)
			if err != nil {
				return nil, err
			}
			patches = append(patches, operations.ReplacePatchOperation(fmt.Sprintf("/spec/generators/%d/git/repoURL", genIdx), patchedURL))
		}
	}

	if appSet.Spec.Template != nil {
		spec := appSet.Spec.Template.Spec
		if spec.Source != nil && spec.Source.RepoURL != "" {
			patchedURL, err := getPatchedRepoURL(ctx, spec.Source.RepoURL, registryAddress, clusterIP, s.GitServer)
			if err != nil {
				return nil, err
			}
			patches = append(patches, operations.ReplacePatchOperation("/spec/template/spec/source/repoURL", patchedURL))
		}
		for srcIdx, source := range spec.Sources {
			if source.RepoURL == "" {
				continue
			}
			patchedURL, err := getPatchedRepoURL(ctx, source.RepoURL, registryAddress, clusterIP, s.GitServer)
			if err != nil {
				return nil, err
			}
			patches = append(patches, operations.ReplacePatchOperation(fmt.Sprintf("/spec/template/spec/sources/%d/repoURL", srcIdx), patchedURL))
		}
	}

	patches = append(patches, getLabelPatch(appSet.Labels))

	return &operations.Result{
		Allowed:  true,
		PatchOps: patches,
	}, nil
}
