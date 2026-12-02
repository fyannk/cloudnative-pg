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

package e2e

import (
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	"github.com/cloudnative-pg/cloudnative-pg/tests"
	clusterasserts "github.com/cloudnative-pg/cloudnative-pg/tests/internal/asserts/cluster"
	"github.com/cloudnative-pg/cloudnative-pg/tests/utils/clusterutils"
	"github.com/cloudnative-pg/cloudnative-pg/tests/utils/operator"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	// metadataPropagationConfigMapName is the name of the ConfigMap the
	// operator reads its configuration from when it starts
	metadataPropagationConfigMapName = "cnpg-controller-manager-config"

	// metadataPropagationReloadTimeout is the time, in seconds, given to the
	// operator to be ready again after a restart
	metadataPropagationReloadTimeout = 180
)

// metadataPropagationSaveOperatorConfiguration records the operator
// ConfigMap, or its absence, and returns the function putting it back and
// restarting the operator. It is registered with DeferCleanup before the
// first change.
func metadataPropagationSaveOperatorConfiguration() func() {
	GinkgoHelper()

	operatorNamespace, err := operator.NamespaceName(env.Ctx, env.Client)
	Expect(err).ToNot(HaveOccurred())

	key := ctrlclient.ObjectKey{Namespace: operatorNamespace, Name: metadataPropagationConfigMapName}
	initial := &corev1.ConfigMap{}
	err = env.Client.Get(env.Ctx, key, initial)
	existed := !apierrors.IsNotFound(err)
	if existed {
		Expect(err).ToNot(HaveOccurred())
	}

	return func() {
		GinkgoHelper()

		err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			current := &corev1.ConfigMap{}
			err := env.Client.Get(env.Ctx, key, current)
			switch {
			case apierrors.IsNotFound(err) && !existed:
				return nil
			case apierrors.IsNotFound(err):
				return env.Client.Create(env.Ctx, &corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Namespace:   key.Namespace,
						Name:        key.Name,
						Labels:      initial.Labels,
						Annotations: initial.Annotations,
					},
					Data: initial.Data,
				})
			case err != nil:
				return err
			case !existed:
				return env.Client.Delete(env.Ctx, current)
			}
			current.Data = initial.Data
			return env.Client.Update(env.Ctx, current)
		})
		Expect(err).ToNot(HaveOccurred())

		Expect(operator.ReloadDeployment(env.Ctx, env.Client, metadataPropagationReloadTimeout)).To(Succeed())
	}
}

// metadataPropagationSetOperatorConfiguration sets the given settings in the
// operator ConfigMap, creating it when missing and leaving its other
// settings as they are, then restarts the operator, which reads it when it
// starts.
func metadataPropagationSetOperatorConfiguration(settings map[string]string) {
	GinkgoHelper()

	operatorNamespace, err := operator.NamespaceName(env.Ctx, env.Client)
	Expect(err).ToNot(HaveOccurred())

	key := ctrlclient.ObjectKey{Namespace: operatorNamespace, Name: metadataPropagationConfigMapName}
	err = retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		configMap := &corev1.ConfigMap{}
		err := env.Client.Get(env.Ctx, key, configMap)
		if apierrors.IsNotFound(err) {
			return env.Client.Create(env.Ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
				Data:       settings,
			})
		}
		if err != nil {
			return err
		}
		if configMap.Data == nil {
			configMap.Data = map[string]string{}
		}
		maps.Copy(configMap.Data, settings)
		return env.Client.Update(env.Ctx, configMap)
	})
	Expect(err).ToNot(HaveOccurred())

	Expect(operator.ReloadDeployment(env.Ctx, env.Client, metadataPropagationReloadTimeout)).To(Succeed())
}

// The labels and annotations per kind of object: the `metadataPropagation`
// rules of a Cluster and the DEFAULT_METADATA and MANDATORY_METADATA
// settings of the operator. See "Labels and annotations per kind of object"
// and "Default and mandatory labels and annotations" in
// docs/src/labels_annotations.md.
var _ = Describe("Metadata propagation rules", Serial, Ordered,
	Label(tests.LabelDisruptive, tests.LabelClusterMetadata), func() {
		const (
			clusterFile     = fixturesDir + "/metadata_propagation/cluster-metadata-propagation.yaml.template"
			clusterName     = "metadata-propagation"
			namespacePrefix = "metadata-propagation"
			level           = tests.Medium

			mandatoryLabel  = "metadata-e2e/mandatory"
			defaultLabel    = "metadata-e2e/default"
			overriddenLabel = "metadata-e2e/overridden"
			ruleKey         = "metadata-e2e/rule"

			mandatoryMetadata = `
- targets: [all]
  labels:
    metadata-e2e/mandatory: enforced
`
			defaultMetadata = `
- targets: [pgPods]
  labels:
    metadata-e2e/default: fallback
    metadata-e2e/overridden: from-default
`
		)

		var namespace string

		BeforeEach(func() {
			if testLevelEnv.Depth < int(level) {
				Skip("Test depth is lower than the amount requested for this test")
			}
		})

		BeforeAll(func() {
			if testLevelEnv.Depth < int(level) {
				Skip("Test depth is lower than the amount requested for this test")
			}

			DeferCleanup(metadataPropagationSaveOperatorConfiguration())
			metadataPropagationSetOperatorConfiguration(map[string]string{
				"MANDATORY_METADATA": mandatoryMetadata,
				"DEFAULT_METADATA":   defaultMetadata,
			})

			var err error
			namespace, err = env.CreateUniqueTestNamespace(env.Ctx, env.Client, namespacePrefix)
			Expect(err).ToNot(HaveOccurred())

			// the instances bootstrap in an init container of their Pod: the
			// Pod carries its metadata from its creation
			clusterasserts.AssertCreateCluster(env, testTimeouts, namespace, clusterName, clusterFile)
		})

		It("puts the mandatory, default and rule labels on the instance Pods", func() {
			Eventually(func(g Gomega) {
				podList, err := clusterutils.ListPods(env.Ctx, env.Client, namespace, clusterName)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(podList.Items).To(HaveLen(2))
				for _, pod := range podList.Items {
					// MANDATORY_METADATA wins over inheritedMetadata
					g.Expect(pod.Labels).To(HaveKeyWithValue(mandatoryLabel, "enforced"), pod.Name)
					// DEFAULT_METADATA applies when the Cluster does not set the key
					g.Expect(pod.Labels).To(HaveKeyWithValue(defaultLabel, "fallback"), pod.Name)
					// and is replaced when it does
					g.Expect(pod.Labels).To(HaveKeyWithValue(overriddenLabel, "from-cluster"), pod.Name)
					g.Expect(pod.Labels).To(HaveKeyWithValue(ruleKey, "pods"), pod.Name)
				}
			}, 120).Should(Succeed())
		})

		It("never takes a label of the operator from a rule", func() {
			podList, err := clusterutils.ListPods(env.Ctx, env.Client, namespace, clusterName)
			Expect(err).ToNot(HaveOccurred())
			Expect(podList.Items).To(HaveLen(2))
			for _, pod := range podList.Items {
				Expect(pod.Labels[utils.ClusterInstanceRoleLabelName]).To(
					BeElementOf("primary", "replica"), pod.Name)
			}
		})

		It("puts the mandatory label and the rules on the Services and on the PVCs", func() {
			Eventually(func(g Gomega) {
				for _, suffix := range []string{"-rw", "-ro", "-r"} {
					service := &corev1.Service{}
					g.Expect(env.Client.Get(env.Ctx,
						ctrlclient.ObjectKey{Namespace: namespace, Name: clusterName + suffix}, service)).To(Succeed())
					g.Expect(service.Labels).To(HaveKeyWithValue(mandatoryLabel, "enforced"), service.Name)
					g.Expect(service.Labels).To(HaveKeyWithValue(ruleKey, "services"), service.Name)
					// a rule for another target does not reach the Services
					g.Expect(service.Labels).ToNot(HaveKey(defaultLabel), service.Name)
				}

				pvcList := &corev1.PersistentVolumeClaimList{}
				g.Expect(env.Client.List(env.Ctx, pvcList, ctrlclient.InNamespace(namespace),
					ctrlclient.MatchingLabels{utils.ClusterLabelName: clusterName})).To(Succeed())
				g.Expect(pvcList.Items).To(HaveLen(2))
				for _, pvc := range pvcList.Items {
					g.Expect(pvc.Labels).To(HaveKeyWithValue(mandatoryLabel, "enforced"), pvc.Name)
					g.Expect(pvc.Annotations).To(HaveKeyWithValue(ruleKey, "pvcs"), pvc.Name)
					g.Expect(pvc.Labels).ToNot(HaveKey(ruleKey), pvc.Name)
				}
			}, 120).Should(Succeed())
		})

		It("puts the mandatory label on the Secrets, including the CA and certificates", func() {
			cluster, err := clusterutils.Get(env.Ctx, env.Client, namespace, clusterName)
			Expect(err).ToNot(HaveOccurred())

			Eventually(func(g Gomega) {
				for _, name := range []string{
					cluster.GetApplicationSecretName(),
					cluster.GetReplicationSecretName(),
					cluster.GetServerCASecretName(),
					cluster.GetServerTLSSecretName(),
				} {
					secret := &corev1.Secret{}
					g.Expect(env.Client.Get(env.Ctx,
						ctrlclient.ObjectKey{Namespace: namespace, Name: name}, secret)).To(Succeed())
					g.Expect(secret.Labels).To(HaveKeyWithValue(mandatoryLabel, "enforced"), name)
					// the rules for other targets do not reach the Secrets
					g.Expect(secret.Labels).ToNot(HaveKey(defaultLabel), name)
					g.Expect(secret.Labels).ToNot(HaveKey(ruleKey), name)
				}
			}, 120).Should(Succeed())
		})
	})
