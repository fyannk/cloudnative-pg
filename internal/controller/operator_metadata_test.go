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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The copies of the default monitoring queries are shared by the Clusters of
// a namespace: they take the default and mandatory metadata of the operator,
// as every object it creates, and none of the rules of a Cluster
var _ = Describe("the operator metadata on the default monitoring query copies", func() {
	var (
		env                   *testingEnvironment
		operatorNamespace     string
		namespace             string
		cluster               *apiv1.Cluster
		originalConfiguration configuration.Data
	)

	const (
		sourceConfigMap = "monitoring-source"
		sourceSecret    = "monitoring-source"
	)

	BeforeEach(func(ctx SpecContext) {
		env = buildTestEnvironment()
		originalConfiguration = *configuration.Current
		operatorNamespace = newFakeNamespace(env.client)
		namespace = newFakeNamespace(env.client)
		cluster = newFakeCNPGCluster(env.client, namespace)
		configuration.Current.OperatorNamespace = operatorNamespace
		configuration.Current.MonitoringQueriesConfigmap = sourceConfigMap
		configuration.Current.MonitoringQueriesSecret = sourceSecret

		Expect(env.client.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: sourceConfigMap, Namespace: operatorNamespace},
			Data:       map[string]string{apiv1.DefaultMonitoringKey: "queries"},
		})).To(Succeed())
		Expect(env.client.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: sourceSecret, Namespace: operatorNamespace},
			Data:       map[string][]byte{apiv1.DefaultMonitoringKey: []byte("queries")},
		})).To(Succeed())
	})

	AfterEach(func() {
		*configuration.Current = originalConfiguration
	})

	// olderCopyMeta is the metadata an older operator gave its copies, the
	// operator version annotation marking them as its own
	olderCopyMeta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				utils.WatchedLabelName:                "true",
				utils.KubernetesAppManagedByLabelName: utils.ManagerName,
			},
			Annotations: map[string]string{utils.OperatorVersionAnnotationName: "1.29.0"},
		}
	}

	It("gets the default and mandatory metadata of the operator, created or older", func(ctx SpecContext) {
		configuration.Current.DefaultMetadata = `[{"targets": ["all"], "labels": {"team": "unassigned"}}]`
		configuration.Current.MandatoryMetadata = `[{"resources": ["Cluster"], "targets": ["all"],
			"labels": {"cost-centre": "dbaas"}},
			{"targets": ["secrets"], "annotations": {"example.com/kind": "secret"}}]`
		Expect(configuration.Current.ParseDefaultAndMandatoryMetadata()).To(Succeed())
		cluster.Spec.InheritedMetadata = &apiv1.EmbeddedObjectMetadata{Labels: map[string]string{"own": "x"}}

		olderConfigMap := olderCopyMeta(apiv1.DefaultMonitoringConfigMapName)
		olderConfigMap.Labels["team"] = "payments"
		Expect(env.client.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: olderConfigMap,
			Data:       map[string]string{apiv1.DefaultMonitoringKey: "queries"},
		})).To(Succeed())

		Expect(env.clusterReconciler.createOrPatchDefaultMetrics(ctx, cluster)).To(Succeed())

		var configMap corev1.ConfigMap
		Expect(env.client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: apiv1.DefaultMonitoringConfigMapName},
			&configMap)).To(Succeed())
		Expect(configMap.Labels).To(HaveKeyWithValue("cost-centre", "dbaas"))
		Expect(configMap.Labels).To(HaveKeyWithValue("team", "payments"))
		Expect(configMap.Labels).ToNot(HaveKey("own"))
		Expect(configMap.Annotations).ToNot(HaveKey("example.com/kind"))

		var secret corev1.Secret
		Expect(env.client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: apiv1.DefaultMonitoringSecretName},
			&secret)).To(Succeed())
		Expect(secret.Labels).To(HaveKeyWithValue("cost-centre", "dbaas"))
		Expect(secret.Labels).To(HaveKeyWithValue("team", "unassigned"))
		Expect(secret.Annotations).To(HaveKeyWithValue("example.com/kind", "secret"))
		Expect(secret.Annotations).To(HaveKey(utils.OperatorVersionAnnotationName))
	})
})
