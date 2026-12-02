/*
Copyright © contributors to CloudNativePG, established as
CloudNativePG a Series of LF Projects, LLC.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

SPDX-License-Identifier: Apache-2.0
*/

package persistentvolumeclaim

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudnative-pg/machinery/pkg/log"
	corev1 "k8s.io/api/core/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/resources"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
)

type reconciliationUnit func(
	ctx context.Context,
	c client.Client,
	storageConfiguration *apiv1.StorageConfiguration,
	pvc *corev1.PersistentVolumeClaim,
) error

// reconcileExistingPVCs align the existing pvcs to the desired state. A PVC
// whose expansion the API server refuses does not stop the loop: the refusals
// are returned, so that every PVC is attempted and reported. The volumes in
// sizes, the ones with autoGrow, are resized to the size given there instead
// of the one in the specification.
func reconcileExistingPVCs(
	ctx context.Context,
	c client.Client,
	cluster *apiv1.Cluster,
	pvcs []corev1.PersistentVolumeClaim,
	sizes map[pvcGroup]resource.Quantity,
) ([]*volumeExpansionRefusal, error) {
	if len(pvcs) == 0 {
		return nil, nil
	}

	// nothing can apply: the storage sections are not even looked up, as a
	// leftover PVC may have lost its own
	if !cluster.ShouldResizeInUseVolumes() && !HasAutoGrow(cluster) &&
		cluster.Spec.StorageConfiguration.PersistentVolumeClaimTemplate == nil {
		return nil, nil
	}

	contextLogger := log.FromContext(ctx)

	var refusals []*volumeExpansionRefusal
	for idx := range pvcs {
		pvc := &pvcs[idx]

		pvcRole, err := GetExpectedObjectCalculator(pvc.GetLabels())
		if err != nil {
			contextLogger.Error(err,
				"encountered an error while trying to get pvc role from label",
				"role", pvc.Labels[utils.PvcRoleLabelName],
			)
			return nil, err
		}

		storageConfiguration, err := pvcRole.GetStorageConfiguration(cluster)
		if err != nil {
			contextLogger.Error(err,
				"encountered an error while trying to obtain the storage configuration",
				"role", pvc.Labels[utils.PvcRoleLabelName],
				"pvcName", pvc.Name,
			)
			return nil, err
		}

		if size, ok := sizes[pvcGroupFromLabels(pvc.Labels)]; ok {
			storageConfiguration.Size = size.String()
		}

		for _, reconciler := range getReconciliationUnits(cluster, &storageConfiguration) {
			err := reconciler(ctx, c, &storageConfiguration, pvc)
			var refusal *volumeExpansionRefusal
			if errors.As(err, &refusal) {
				refusals = append(refusals, refusal)
				continue
			}
			if err != nil {
				return nil, err
			}
		}
	}

	return refusals, nil
}

// getReconciliationUnits returns the reconciliation units enabled by the
// storage configuration of a PVC role. A PVC is resized when the section of
// its own role allows it, and the one of PGDATA, `.spec.storage`, too: disabling
// the resize there freezes every volume. A section with autoGrow asks for
// the resize of its volumes, and only its own flag counts. The volume
// attributes class is reconciled only when the section of PGDATA has a PVC
// template.
func getReconciliationUnits(
	cluster *apiv1.Cluster,
	storageConfiguration *apiv1.StorageConfiguration,
) []reconciliationUnit {
	var reconciliationUnits []reconciliationUnit

	if storageConfiguration.ShouldResizeInUseVolumes() &&
		(storageConfiguration.GetEffectiveAutoGrow() != nil || cluster.ShouldResizeInUseVolumes()) {
		reconciliationUnits = append(reconciliationUnits, reconcilePVCQuantity)
	}
	if cluster.Spec.StorageConfiguration.PersistentVolumeClaimTemplate != nil {
		reconciliationUnits = append(reconciliationUnits, reconcileVolumeAttributeClass)
	}

	return reconciliationUnits
}

func reconcileVolumeAttributeClass(
	ctx context.Context,
	c client.Client,
	storageConfiguration *apiv1.StorageConfiguration,
	pvc *corev1.PersistentVolumeClaim,
) error {
	if storageConfiguration.PersistentVolumeClaimTemplate == nil {
		return nil
	}

	expectedVolumeAttributesClassName := storageConfiguration.PersistentVolumeClaimTemplate.VolumeAttributesClassName
	if ptr.Equal(expectedVolumeAttributesClassName, pvc.Spec.VolumeAttributesClassName) {
		return nil
	}

	oldPVC := pvc.DeepCopy()
	pvc.Spec.VolumeAttributesClassName = expectedVolumeAttributesClassName
	if err := c.Patch(ctx, pvc, client.MergeFrom(oldPVC)); err != nil {
		return fmt.Errorf("error while changing PVC volume attributes class name: %w", err)
	}

	return nil
}

func reconcilePVCQuantity(
	ctx context.Context,
	c client.Client,
	storageConfiguration *apiv1.StorageConfiguration,
	pvc *corev1.PersistentVolumeClaim,
) error {
	contextLogger := log.FromContext(ctx)

	parsedSize := storageConfiguration.GetSizeOrNil()
	if parsedSize == nil {
		return ErrorInvalidSize
	}
	currentSize := pvc.Spec.Resources.Requests["storage"]

	// the API server refuses to change the request of a PVC not bound to a
	// volume yet: it is resized once bound
	if pvc.Status.Phase == corev1.ClaimPending {
		if !currentSize.Equal(*parsedSize) {
			contextLogger.Debug("PVC not bound yet, its storage requirement is changed once bound",
				"pvcName", pvc.Name, "from", currentSize, "to", parsedSize)
		}
		return nil
	}

	switch currentSize.AsDec().Cmp(parsedSize.AsDec()) {
	case 0:
		return nil
	case 1:
		contextLogger.Warning("cannot decrease storage requirement",
			"from", currentSize, "to", parsedSize,
			"pvcName", pvc.Name)
		return nil
	}

	oldPVC := pvc.DeepCopy()
	// right now we reconcile the metadata in a different set of functions, so it's not needed to do it here
	pvc = resources.NewPersistentVolumeClaimBuilderFromPVC(pvc).
		WithRequests(corev1.ResourceList{"storage": *parsedSize}).
		Build()

	if err := c.Patch(ctx, pvc, client.MergeFrom(oldPVC)); err != nil {
		contextLogger.Error(err, "error while changing PVC storage requirement",
			"pvcName", pvc.Name,
			"pvc", pvc,
			"requests", pvc.Spec.Resources.Requests,
			"oldRequests", oldPVC.Spec.Resources.Requests)
		if apierrs.IsForbidden(err) {
			// the builder changed the PVC in place: the rest of the
			// reconciliation must see the size it still has
			pvc.Spec.Resources.Requests = oldPVC.Spec.Resources.Requests
			return newVolumeExpansionRefusal(pvc, *parsedSize, err)
		}
		return fmt.Errorf("error while changing PVC storage requirement: %w", err)
	}

	return nil
}
