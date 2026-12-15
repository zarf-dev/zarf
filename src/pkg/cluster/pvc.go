// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package cluster

import (
	"context"
	"fmt"

	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// UpdateGiteaPVC updates the existing Gitea persistent volume claim and tells Gitea whether to create or not.
func (c *Cluster) UpdateGiteaPVC(ctx context.Context, pvcName string, shouldRollBack bool) (bool, error) {
	// check if the object exists
	pvc, err := c.Clientset.CoreV1().
		PersistentVolumeClaims(state.ZarfNamespaceName).
		Get(ctx,
			pvcName,
			metav1.GetOptions{})
	if err != nil {
		logger.From(ctx).Debug(err.Error())
		if !errors.IsNotFound(err) {
			return false, err
		}

		// pvc does not exist
		// If a rollback is requested on a nonexistent resource, return an error.
		if shouldRollBack {
			return false, fmt.Errorf("cannot rollback Gitea PVC %q: resource does not exist", pvcName)
		}

		// we should create it
		return true, nil
	}

	// It exists, if a rollback is requested handle it.
	if shouldRollBack {
		delete(pvc.Labels, "app.kubernetes.io/managed-by")
		delete(pvc.Annotations, "meta.helm.sh/release-name")
		delete(pvc.Annotations, "meta.helm.sh/release-namespace")
		_, err := c.Clientset.CoreV1().
			PersistentVolumeClaims(state.ZarfNamespaceName).
			Update(ctx,
				pvc,
				metav1.UpdateOptions{})
		return false, err
	}

	// It exists we need to add the required fields. A user-provided PVC may
	// have no labels or annotations, so initialize the maps before writing.
	if pvc.Labels == nil {
		pvc.Labels = make(map[string]string)
	}
	if pvc.Annotations == nil {
		pvc.Annotations = make(map[string]string)
	}
	pvc.Labels["app.kubernetes.io/managed-by"] = "Helm"
	pvc.Annotations["meta.helm.sh/release-name"] = "zarf-gitea"
	pvc.Annotations["meta.helm.sh/release-namespace"] = "zarf"
	_, err = c.Clientset.CoreV1().
		PersistentVolumeClaims(state.ZarfNamespaceName).
		Update(ctx, pvc, metav1.UpdateOptions{})
	return false, err
}
