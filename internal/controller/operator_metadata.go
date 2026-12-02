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

package controller

import (
	"context"
	"maps"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/metadatarules"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
)

// setOperatorMetadata puts on an object the labels and annotations of the
// DEFAULT_METADATA and MANDATORY_METADATA rules for the objects of a Cluster
// of the given kind, and the label of the filtered cache. It is meant for
// the objects the operator creates for the Clusters of a namespace and not
// one of them, such as the copies of the default monitoring queries, or for
// a resource of a Cluster without rules of its own, such as a DatabaseRole:
// the rules of a Cluster do not apply to them. It tells whether it changed
// the object.
func setOperatorMetadata(object *metav1.ObjectMeta, target metadatarules.Target) bool {
	layers := configuration.Current.MetadataLayers(metadatarules.ClusterResource, metadatarules.Set{})
	labels := layers.Labels(target, object.Labels)
	labels[utils.ReconcileLabelName] = reconcileLabelValue
	annotations := layers.Annotations(target, object.Annotations)

	changed := false
	if !maps.Equal(labels, object.Labels) {
		object.Labels = labels
		changed = true
	}
	if !maps.Equal(annotations, object.Annotations) {
		object.Annotations = annotations
		changed = true
	}
	return changed
}

// ensureOperatorMetadata patches an existing object with the metadata of
// setOperatorMetadata, when it lacks some: an object created by an older
// operator, or before a rule was added
func ensureOperatorMetadata(
	ctx context.Context,
	cli client.Client,
	object client.Object,
	objectMeta *metav1.ObjectMeta,
	target metadatarules.Target,
) error {
	orig := object.DeepCopyObject().(client.Object)
	if !setOperatorMetadata(objectMeta, target) {
		return nil
	}
	return cli.Patch(ctx, object, client.MergeFrom(orig))
}
