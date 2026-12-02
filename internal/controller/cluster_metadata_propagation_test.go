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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8client "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/postgres"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/reconciler/persistentvolumeclaim"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/specs"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A Pod created again for an existing instance, to reattach its PVC, gets the
// metadata of the instance Pods, as a new one does
var _ = Describe("The metadata of a reattached instance Pod", func() {
	It("comes from the rules of pgPods, the defaults and the mandatory values", func(ctx SpecContext) {
		previous := configuration.Current
		configuration.Current = configuration.NewConfiguration()
		DeferCleanup(func() { configuration.Current = previous })
		configuration.Current.MandatoryMetadata = `[{"targets": ["allPods"], "labels": {"cost-centre": "dbaas"}}]`
		Expect(configuration.Current.ParseDefaultAndMandatoryMetadata()).To(Succeed())

		env := buildTestEnvironment()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.Instances = 3
			c.Spec.MetadataPropagation = []apiv1.MetadataPropagationRule{
				{Targets: []apiv1.MetadataPropagationTarget{"pgPods"}, Labels: map[string]string{"tier": "db"}},
				{Targets: []apiv1.MetadataPropagationTarget{"services"}, Labels: map[string]string{"tier": "lb"}},
			}
		})
		cluster.Status.ReadyInstances = 1

		primaryPod, err := specs.NewInstance(ctx, *cluster, 1)
		Expect(err).ToNot(HaveOccurred())
		primaryPod.Status = corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		}
		fencedPod, err := specs.NewInstance(ctx, *cluster, 2)
		Expect(err).ToNot(HaveOccurred())
		fencedPod.Status = corev1.PodStatus{Phase: corev1.PodRunning}

		// Instance 3's Pod is missing: it is reattached to its PVC
		pvcs := newFakePVC(env.client, cluster, 3, persistentvolumeclaim.StatusReady)
		cluster.Status.UnusablePVC = []string{specs.GetInstanceName(cluster.Name, 3)}

		res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster,
			&managedResources{
				instances: corev1.PodList{Items: []corev1.Pod{*primaryPod, *fencedPod}},
				pvcs:      corev1.PersistentVolumeClaimList{Items: pvcs},
			},
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{
				{Pod: primaryPod, IsPodReady: true, IsPrimary: true},
				{Pod: fencedPod, IsPodReady: false, MightBeUnavailable: true, IsFenced: true},
			}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res).To(Equal(reconcile.Result{RequeueAfter: time.Second}))

		var pods corev1.PodList
		Expect(env.client.List(ctx, &pods)).To(Succeed())
		Expect(pods.Items).To(HaveLen(1))
		Expect(pods.Items[0].Labels).To(HaveKeyWithValue("tier", "db"))
		Expect(pods.Items[0].Labels).To(HaveKeyWithValue("cost-centre", "dbaas"))
	})
})

// The pull Secret of a Cluster is created once: the one already there gets
// the metadata of the Secrets, unless a stale cache does not hold it yet
var _ = Describe("The metadata of the pull Secret of a Cluster", func() {
	var (
		env     *testingEnvironment
		cluster *apiv1.Cluster
	)

	BeforeEach(func(ctx SpecContext) {
		previous := configuration.Current
		configuration.Current = configuration.NewConfiguration()
		DeferCleanup(func() { configuration.Current = previous })
		configuration.Current.OperatorNamespace = "operators"
		configuration.Current.OperatorPullSecretName = "operator-pull"

		env = buildTestEnvironment()
		cluster = newFakeCNPGCluster(env.client, newFakeNamespace(env.client))
		Expect(env.client.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "operator-pull", Namespace: "operators"},
		})).To(Succeed())
	})

	It("is set on the pull Secret created before a rule", func(ctx SpecContext) {
		name, err := env.clusterReconciler.copyPullSecretFromOperator(ctx, cluster)
		Expect(err).ToNot(HaveOccurred())

		cluster.Spec.MetadataPropagation = []apiv1.MetadataPropagationRule{
			{Targets: []apiv1.MetadataPropagationTarget{"secrets"}, Labels: map[string]string{"vault": "sync"}},
		}
		Expect(env.clusterReconciler.copyPullSecretFromOperator(ctx, cluster)).To(Equal(name))

		var secret corev1.Secret
		Expect(env.client.Get(ctx, k8client.ObjectKey{Namespace: cluster.Namespace, Name: name},
			&secret)).To(Succeed())
		Expect(secret.Labels).To(HaveKeyWithValue("vault", "sync"))
	})

	// A stale cache answers NotFound for a Secret that exists
	It("accepts a pull Secret created meanwhile", func(ctx SpecContext) {
		pullSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Name: cluster.Name + "-pull", Namespace: cluster.Namespace,
		}}
		Expect(env.client.Create(ctx, pullSecret)).To(Succeed())
		env.clusterReconciler.Client = interceptor.NewClient(env.client, interceptor.Funcs{
			Get: func(ctx context.Context, c k8client.WithWatch, key k8client.ObjectKey, obj k8client.Object,
				opts ...k8client.GetOption,
			) error {
				if key.Name == pullSecret.Name {
					return apierrs.NewNotFound(schema.GroupResource{Resource: "secrets"}, key.Name)
				}
				return c.Get(ctx, key, obj, opts...)
			},
		})

		name, err := env.clusterReconciler.copyPullSecretFromOperator(ctx, cluster)
		Expect(err).ToNot(HaveOccurred())
		Expect(name).To(Equal(pullSecret.Name))
	})
})
