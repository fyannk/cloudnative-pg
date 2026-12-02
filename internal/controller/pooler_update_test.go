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
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	k8client "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	schemeBuilder "github.com/cloudnative-pg/cloudnative-pg/internal/scheme"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/specs/pgbouncer"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("unit test of pooler_update reconciliation logic", func() {
	var env *testingEnvironment

	AfterEach(func() {
		configuration.Current = configuration.NewConfiguration()
	})

	BeforeEach(func() {
		env = buildTestEnvironment()
		configuration.Current = configuration.NewConfiguration()
	})

	It("it should test the deployment update logic", func() {
		ctx := context.Background()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Deployment: nil, Cluster: cluster}

		By("making sure that the deployment doesn't already exists", func() {
			deployment := &appsv1.Deployment{}
			err := env.client.Get(
				ctx,
				types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace},
				deployment,
			)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		By("making sure that updateDeployment creates the deployment", func() {
			err := env.poolerReconciler.updateDeployment(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Deployment).ToNot(BeNil())

			deployment := getPoolerDeployment(ctx, env.client, pooler)
			Expect(deployment.Spec.Replicas).To(Equal(pooler.Spec.Instances))
		})

		By("making sure that if the pooler.spec doesn't change the deployment isn't updated", func() {
			beforeDep := getPoolerDeployment(ctx, env.client, pooler)

			err := env.poolerReconciler.updateDeployment(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			afterDep := getPoolerDeployment(ctx, env.client, pooler)
			Expect(beforeDep.ResourceVersion).To(Equal(afterDep.ResourceVersion))
			Expect(beforeDep.Annotations[utils.PoolerSpecHashAnnotationName]).
				To(Equal(afterDep.Annotations[utils.PoolerSpecHashAnnotationName]))
		})

		By("making sure that the deployments gets updated if the pooler.spec changes", func() {
			const instancesNumber int32 = 3
			poolerUpdate := pooler.DeepCopy()
			poolerUpdate.Spec.Instances = ptr.To(instancesNumber)

			beforeDep := getPoolerDeployment(ctx, env.client, poolerUpdate)

			err := env.poolerReconciler.updateDeployment(ctx, poolerUpdate, res)
			Expect(err).ToNot(HaveOccurred())

			afterDep := getPoolerDeployment(ctx, env.client, poolerUpdate)

			Expect(beforeDep.ResourceVersion).ToNot(Equal(afterDep.ResourceVersion))
			Expect(beforeDep.Annotations[utils.PoolerSpecHashAnnotationName]).
				ToNot(Equal(afterDep.Annotations[utils.PoolerSpecHashAnnotationName]))
			Expect(*afterDep.Spec.Replicas).To(Equal(instancesNumber))
		})

		By("leaving the existing deployment untouched when the image becomes unresolved", func() {
			beforeDep := getPoolerDeployment(ctx, env.client, pooler)

			brokenPooler := pooler.DeepCopy()
			brokenPooler.Status.Image = ""
			brokenPooler.Spec.Instances = ptr.To(int32(7))

			err := env.poolerReconciler.updateDeployment(ctx, brokenPooler, res)
			Expect(err).ToNot(HaveOccurred())

			afterDep := getPoolerDeployment(ctx, env.client, pooler)
			Expect(afterDep.ResourceVersion).To(Equal(beforeDep.ResourceVersion))
			Expect(*afterDep.Spec.Replicas).To(Equal(*beforeDep.Spec.Replicas))
		})
	})

	It("does not create a deployment when the image cannot be resolved", func() {
		ctx := context.Background()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		pooler.Status.Image = ""
		res := &poolerManagedResources{Deployment: nil, Cluster: cluster}

		err := env.poolerReconciler.updateDeployment(ctx, pooler, res)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Deployment).To(BeNil())

		deployment := &appsv1.Deployment{}
		getErr := env.client.Get(
			ctx,
			types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace},
			deployment,
		)
		Expect(apierrors.IsNotFound(getErr)).To(BeTrue())
	})

	It("should test the ServiceAccount and RBAC update logic", func() {
		ctx := context.Background()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Cluster: cluster, ServiceAccount: nil}

		By("making sure the serviceAccount doesn't already exist", func() {
			sa := &corev1.ServiceAccount{}

			err := env.client.Get(ctx, types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace}, sa)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		By("making sure that updateServiceAccount function creates the SA", func() {
			err := env.poolerReconciler.updateServiceAccount(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			sa := &corev1.ServiceAccount{}

			err = env.client.Get(ctx, types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace}, sa)
			Expect(err).ToNot(HaveOccurred())

			Expect(sa.ImagePullSecrets).To(BeEmpty())

			res.ServiceAccount = sa
		})

		By("making sure that SA isn't updated if we don't change anything", func() {
			// the managedResources object is mutated, so we need to store the information
			beforeResourceVersion := res.ServiceAccount.ResourceVersion

			err := env.poolerReconciler.updateServiceAccount(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			afterSa := &corev1.ServiceAccount{}

			err = env.client.Get(ctx, types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace}, afterSa)
			Expect(err).ToNot(HaveOccurred())

			Expect(beforeResourceVersion).To(Equal(afterSa.ResourceVersion))
		})

		By("creating the requirement for the imagePullSecret", func() {
			namespace := newFakeNamespace(env.client)

			configuration.Current.OperatorPullSecretName = "test-secret-pull"
			configuration.Current.OperatorNamespace = namespace

			pullSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      configuration.Current.OperatorPullSecretName,
					Namespace: configuration.Current.OperatorNamespace,
				},
				Data: map[string][]byte{
					corev1.TLSCertKey:       []byte("test-cert"),
					corev1.TLSPrivateKeyKey: []byte("test-key"),
				},
				Type: corev1.SecretTypeTLS,
			}

			err := env.client.Create(ctx, pullSecret)
			Expect(err).ToNot(HaveOccurred())
		})

		By("making sure it updates the SA if there are changes", func() {
			// the managedResources object is mutated, so we need to store the information
			beforeResourceVersion := res.ServiceAccount.ResourceVersion

			err := env.poolerReconciler.updateServiceAccount(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			afterSa := &corev1.ServiceAccount{}
			err = env.client.Get(ctx, types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace}, afterSa)
			Expect(err).ToNot(HaveOccurred())

			Expect(afterSa.ImagePullSecrets).To(HaveLen(1))
			Expect(afterSa.ImagePullSecrets).To(ContainElement(corev1.LocalObjectReference{
				Name: pooler.Name + "-pull",
			}))
			Expect(beforeResourceVersion).ToNot(Equal(afterSa.ResourceVersion))
		})

		By("making sure RBAC doesn't exist", func() {
			role := &rbacv1.Role{}
			err := env.client.Get(ctx, types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace}, role)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())

			roleBinding := &rbacv1.RoleBinding{}
			err = env.client.Get(ctx, types.NamespacedName{Name: pooler.Name, Namespace: pooler.Namespace}, roleBinding)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		By("making sure that updateRBAC function creates the RBAC", func() {
			err := env.poolerReconciler.updateRBAC(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			expectedRole := pgbouncer.Role(pooler)
			role := &rbacv1.Role{}
			err = env.client.Get(ctx, types.NamespacedName{Name: expectedRole.Name, Namespace: expectedRole.Namespace}, role)
			Expect(err).ToNot(HaveOccurred())

			Expect(expectedRole.Rules).To(Equal(role.Rules))

			expectedRb := pgbouncer.RoleBinding(pooler, pooler.GetServiceAccountName())
			roleBinding := &rbacv1.RoleBinding{}
			err = env.client.Get(ctx, types.NamespacedName{Name: expectedRb.Name, Namespace: expectedRb.Namespace}, roleBinding)
			Expect(err).ToNot(HaveOccurred())

			Expect(expectedRb.Subjects).To(Equal(roleBinding.Subjects))
			Expect(expectedRb.RoleRef).To(Equal(roleBinding.RoleRef))
		})
	})

	It("should validate and use custom ServiceAccount", func() {
		ctx := context.Background()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)

		pooler := &apiv1.Pooler{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pooler-custom-sa",
				Namespace: namespace,
			},
			Spec: apiv1.PoolerSpec{
				Cluster: apiv1.LocalObjectReference{
					Name: cluster.Name,
				},
				Type:               "rw",
				Instances:          ptr.To(int32(1)),
				ServiceAccountName: "shared-sa",
				PgBouncer: &apiv1.PgBouncerSpec{
					PoolMode: apiv1.PgBouncerPoolModeSession,
				},
			},
		}
		Expect(env.client.Create(ctx, pooler)).To(Succeed())
		pooler.TypeMeta = metav1.TypeMeta{
			Kind:       apiv1.PoolerKind,
			APIVersion: apiv1.SchemeGroupVersion.String(),
		}

		By("failing when specified ServiceAccount doesn't exist", func() {
			res := &poolerManagedResources{Cluster: cluster, ServiceAccount: nil}
			err := env.poolerReconciler.updateServiceAccount(ctx, pooler, res)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("not found"))
		})

		By("succeeding when specified ServiceAccount exists", func() {
			sharedSA := &corev1.ServiceAccount{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "shared-sa",
					Namespace: namespace,
				},
			}
			Expect(env.client.Create(ctx, sharedSA)).To(Succeed())

			res := &poolerManagedResources{Cluster: cluster, ServiceAccount: nil}
			err := env.poolerReconciler.updateServiceAccount(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			// Verify no SA was created with the pooler name
			sa := &corev1.ServiceAccount{}
			err = env.client.Get(ctx, types.NamespacedName{
				Name: pooler.Name, Namespace: namespace,
			}, sa)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		By("creating RoleBinding referencing the custom ServiceAccount", func() {
			res := &poolerManagedResources{Cluster: cluster, RoleBinding: nil}
			err := env.poolerReconciler.updateRBAC(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			rb := &rbacv1.RoleBinding{}
			err = env.client.Get(ctx, types.NamespacedName{
				Name: pooler.Name, Namespace: namespace,
			}, rb)
			Expect(err).ToNot(HaveOccurred())
			Expect(rb.Subjects).To(HaveLen(1))
			Expect(rb.Subjects[0].Kind).To(Equal("ServiceAccount"))
			Expect(rb.Subjects[0].Name).To(Equal("shared-sa"))
			Expect(rb.Subjects[0].Namespace).To(Equal(namespace))
		})
	})

	It("should reconcileService works correctly", func() {
		ctx := context.Background()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Cluster: cluster}

		By("making sure the service doesn't exist", func() {
			svc := &corev1.Service{}
			expectedSVC, err := pgbouncer.Service(pooler, cluster)
			Expect(err).ToNot(HaveOccurred())
			err = env.client.Get(ctx, types.NamespacedName{Name: expectedSVC.Name, Namespace: expectedSVC.Namespace}, svc)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		By("making sure it creates the service", func() {
			err := env.poolerReconciler.reconcileService(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			svc := &corev1.Service{}
			expectedSVC, err := pgbouncer.Service(pooler, cluster)
			Expect(err).ToNot(HaveOccurred())
			err = env.client.Get(ctx, types.NamespacedName{Name: expectedSVC.Name, Namespace: expectedSVC.Namespace}, svc)
			Expect(err).ToNot(HaveOccurred())

			Expect(expectedSVC.Labels[utils.ClusterLabelName]).To(Equal(cluster.Name))
			Expect(expectedSVC.Labels[utils.PgbouncerNameLabel]).To(Equal(pooler.Name))
			Expect(expectedSVC.Spec.Selector).To(Equal(svc.Spec.Selector))
			Expect(expectedSVC.Spec.Ports).To(Equal(svc.Spec.Ports))
			Expect(expectedSVC.Spec.Type).To(Equal(svc.Spec.Type))
			res.Service = svc
		})

		By("making sure the svc doesn't get updated if there are not changes", func() {
			previousService := res.Service.DeepCopy()
			err := env.poolerReconciler.reconcileService(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			svc := &corev1.Service{}
			expectedSVC, err := pgbouncer.Service(pooler, cluster)
			Expect(err).ToNot(HaveOccurred())
			err = env.client.Get(ctx, types.NamespacedName{Name: expectedSVC.Name, Namespace: expectedSVC.Namespace}, svc)
			Expect(err).ToNot(HaveOccurred())
			Expect(previousService.Spec).To(BeEquivalentTo(svc.Spec))
			Expect(previousService.Labels).To(BeEquivalentTo(svc.Labels))
		})

		By("making sure it reconciles if differences from the living and expected service are present", func() {
			previousName := cluster.Name
			previousResourceVersion := res.Service.ResourceVersion
			cluster.Name = "new-name"

			err := env.poolerReconciler.reconcileService(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			svc := &corev1.Service{}
			expectedSVC, err := pgbouncer.Service(pooler, cluster)
			Expect(err).ToNot(HaveOccurred())
			err = env.client.Get(ctx, types.NamespacedName{Name: expectedSVC.Name, Namespace: expectedSVC.Namespace}, svc)
			Expect(err).ToNot(HaveOccurred())
			Expect(previousResourceVersion).ToNot(Equal(svc.ResourceVersion))
			Expect(expectedSVC.Labels[utils.ClusterLabelName]).ToNot(Equal(previousName))
			Expect(expectedSVC.Labels[utils.ClusterLabelName]).To(Equal(cluster.Name))
		})
	})

	It("should not reconcile if pooler has podSpec reconciliation disabled", func() {
		ctx := context.Background()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Deployment: nil, Cluster: cluster}
		By("setting the reconcilePodSpec annotation to disabled on the pooler ", func() {
			pooler.Annotations[utils.ReconcilePodSpecAnnotationName] = "disabled"
			pooler.Spec.Template = &apiv1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: ptr.To(int64(100)),
				},
			}
		})

		By("making sure that updateDeployment creates the deployment", func() {
			err := env.poolerReconciler.updateDeployment(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Deployment).ToNot(BeNil())

			deployment := getPoolerDeployment(ctx, env.client, pooler)
			Expect(deployment.Spec.Replicas).To(Equal(pooler.Spec.Instances))
		})

		By("making sure pooler change does not update the deployment", func() {
			beforeDep := getPoolerDeployment(ctx, env.client, pooler)
			pooler.Spec.Template.Spec.TerminationGracePeriodSeconds = ptr.To(int64(200))
			err := env.poolerReconciler.updateDeployment(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			afterDep := getPoolerDeployment(ctx, env.client, pooler)
			Expect(afterDep.Spec.Template.Spec.TerminationGracePeriodSeconds).To(
				Equal(beforeDep.Spec.Template.Spec.TerminationGracePeriodSeconds))
			Expect(beforeDep.Annotations[utils.PoolerSpecHashAnnotationName]).
				NotTo(Equal(afterDep.Annotations[utils.PoolerSpecHashAnnotationName]))
		})

		By("making sure that the deployments gets updated if the pooler.spec changes", func() {
			const instancesNumber int32 = 3
			poolerUpdate := pooler.DeepCopy()
			poolerUpdate.Spec.Instances = ptr.To(instancesNumber)

			beforeDep := getPoolerDeployment(ctx, env.client, poolerUpdate)

			err := env.poolerReconciler.updateDeployment(ctx, poolerUpdate, res)
			Expect(err).ToNot(HaveOccurred())

			afterDep := getPoolerDeployment(ctx, env.client, poolerUpdate)
			Expect(beforeDep.Annotations[utils.PoolerSpecHashAnnotationName]).
				ToNot(Equal(afterDep.Annotations[utils.PoolerSpecHashAnnotationName]))
			Expect(*afterDep.Spec.Replicas).To(Equal(instancesNumber))
		})

		By("enable again, making sure pooler change updates the deployment", func() {
			delete(pooler.Annotations, utils.ReconcilePodSpecAnnotationName)
			beforeDep := getPoolerDeployment(ctx, env.client, pooler)
			pooler.Spec.Template.Spec.TerminationGracePeriodSeconds = ptr.To(int64(300))
			err := env.poolerReconciler.updateDeployment(ctx, pooler, res)
			Expect(err).ToNot(HaveOccurred())

			afterDep := getPoolerDeployment(ctx, env.client, pooler)
			Expect(afterDep.Spec.Template.Spec.TerminationGracePeriodSeconds).NotTo(
				Equal(beforeDep.Spec.Template.Spec.TerminationGracePeriodSeconds))
			Expect(afterDep.Spec.Template.Spec.TerminationGracePeriodSeconds).To(Equal(ptr.To(int64(300))))
			Expect(beforeDep.Annotations[utils.PoolerSpecHashAnnotationName]).
				NotTo(Equal(afterDep.Annotations[utils.PoolerSpecHashAnnotationName]))
		})
	})
})

var _ = Describe("a Pooler Deployment created without the reconcile label", func() {
	// What the replacement of an operator that does not set the label finds
	unlabelled := func(ctx context.Context, env *testingEnvironment) (*apiv1.Pooler, *poolerManagedResources) {
		cluster := newFakeCNPGCluster(env.client, newFakeNamespace(env.client))
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Cluster: cluster}
		Expect(env.poolerReconciler.updateDeployment(ctx, pooler, res)).To(Succeed())
		orig := res.Deployment.DeepCopy()
		delete(res.Deployment.Labels, utils.ReconcileLabelName)
		delete(res.Deployment.Spec.Template.Labels, utils.ReconcileLabelName)
		Expect(env.client.Patch(ctx, res.Deployment, k8client.MergeFrom(orig))).To(Succeed())
		return pooler, res
	}

	It("keeps its pod template when the pod spec reconciliation is disabled", func(ctx SpecContext) {
		env := buildTestEnvironment()
		pooler, res := unlabelled(ctx, env)
		pooler.Annotations[utils.ReconcilePodSpecAnnotationName] = "disabled"
		before := getPoolerDeployment(ctx, env.client, pooler)

		Expect(env.poolerReconciler.updateDeployment(ctx, pooler, res)).To(Succeed())

		after := getPoolerDeployment(ctx, env.client, pooler)
		Expect(after.Labels).To(HaveKeyWithValue(utils.ReconcileLabelName, "true"))
		Expect(after.Spec.Template).To(Equal(before.Spec.Template))

		By("not writing it again at the next reconciliation")
		Expect(env.poolerReconciler.updateDeployment(ctx, pooler, res)).To(Succeed())
		Expect(getPoolerDeployment(ctx, env.client, pooler).ResourceVersion).To(Equal(after.ResourceVersion))

		By("labelling the template once the reconciliation is enabled again")
		delete(pooler.Annotations, utils.ReconcilePodSpecAnnotationName)
		Expect(env.poolerReconciler.updateDeployment(ctx, pooler, res)).To(Succeed())
		Expect(getPoolerDeployment(ctx, env.client, pooler).Spec.Template.Labels).
			To(HaveKeyWithValue(utils.ReconcileLabelName, "true"))
	})

	It("gets the label on its pod template otherwise", func(ctx SpecContext) {
		env := buildTestEnvironment()
		pooler, res := unlabelled(ctx, env)

		Expect(env.poolerReconciler.updateDeployment(ctx, pooler, res)).To(Succeed())

		after := getPoolerDeployment(ctx, env.client, pooler)
		Expect(after.Labels).To(HaveKeyWithValue(utils.ReconcileLabelName, "true"))
		Expect(after.Spec.Template.Labels).To(HaveKeyWithValue(utils.ReconcileLabelName, "true"))
	})
})

var _ = Describe("ensureServiceAccountPullSecret", func() {
	var (
		r                *PoolerReconciler
		pooler           *apiv1.Pooler
		conf             *configuration.Data
		pullSecret       *corev1.Secret
		poolerSecretName string
	)

	generateOperatorPullSecret := func() *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "test",
				Name:      "pull-secret",
			},
			Type: corev1.SecretTypeBasicAuth,
			Data: map[string][]byte{
				corev1.BasicAuthUsernameKey: []byte("some-username"),
				corev1.BasicAuthPasswordKey: []byte("some-password"),
			},
		}
	}

	BeforeEach(func() {
		pullSecret = generateOperatorPullSecret()

		conf = &configuration.Data{
			OperatorNamespace:      pullSecret.Namespace,
			OperatorPullSecretName: pullSecret.Name,
		}

		pooler = &apiv1.Pooler{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "v1",
				Kind:       "Pooler",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "some-pooler",
				Namespace: "pooler-namespace",
			},
		}

		poolerSecretName = fmt.Sprintf("%s-pull", pooler.Name)

		knownScheme := schemeBuilder.BuildWithAllKnownScheme()
		r = &PoolerReconciler{
			Client: fake.NewClientBuilder().
				WithScheme(knownScheme).
				WithObjects(pullSecret, pooler).
				Build(),
			Scheme: knownScheme,
		}
	})

	It("should create the pull secret", func(ctx SpecContext) {
		name, err := r.ensureServiceAccountPullSecret(ctx, pooler, conf)
		Expect(err).ToNot(HaveOccurred())
		Expect(name).To(Equal(poolerSecretName))
	})

	It("should not change the pull secret if it matches", func(ctx SpecContext) {
		By("creating the secret before triggering the reconcile")
		secret := generateOperatorPullSecret()
		secret.Name = poolerSecretName
		secret.Namespace = pooler.Namespace
		err := ctrl.SetControllerReference(pooler, secret, r.Scheme)
		Expect(err).ToNot(HaveOccurred())
		err = r.Create(ctx, secret)
		Expect(err).ToNot(HaveOccurred())

		By("fetching the remote secret")
		var remoteSecret corev1.Secret
		err = r.Get(ctx, k8client.ObjectKeyFromObject(secret), &remoteSecret)
		Expect(err).ToNot(HaveOccurred())

		By("triggering the reconciliation")
		name, err := r.ensureServiceAccountPullSecret(ctx, pooler, conf)
		Expect(err).ToNot(HaveOccurred())
		Expect(name).To(Equal(poolerSecretName))

		By("ensuring the resource is the same")
		var remoteSecretAfter corev1.Secret
		err = r.Get(ctx, k8client.ObjectKeyFromObject(secret), &remoteSecretAfter)
		Expect(err).ToNot(HaveOccurred())
		Expect(remoteSecret).To(BeEquivalentTo(remoteSecret))
	})

	It("should reconcile the secret if it doesn't match", func(ctx SpecContext) {
		By("creating the secret before triggering the reconcile")
		secret := generateOperatorPullSecret()
		secret.Name = poolerSecretName
		secret.Namespace = pooler.Namespace
		secret.Data[corev1.BasicAuthUsernameKey] = []byte("bad-name")
		err := ctrl.SetControllerReference(pooler, secret, r.Scheme)
		Expect(err).ToNot(HaveOccurred())
		err = r.Create(ctx, secret)
		Expect(err).ToNot(HaveOccurred())

		By("fetching the remote secret")
		var remoteSecret corev1.Secret
		err = r.Get(ctx, k8client.ObjectKeyFromObject(secret), &remoteSecret)
		Expect(err).ToNot(HaveOccurred())

		By("triggering the reconciliation")
		name, err := r.ensureServiceAccountPullSecret(ctx, pooler, conf)
		Expect(err).ToNot(HaveOccurred())
		Expect(name).To(Equal(poolerSecretName))

		By("ensuring the resource is not the same")
		var remoteSecretAfter corev1.Secret
		err = r.Get(ctx, k8client.ObjectKeyFromObject(secret), &remoteSecretAfter)
		Expect(err).ToNot(HaveOccurred())
		Expect(remoteSecret).ToNot(BeEquivalentTo(remoteSecretAfter))
	})
})

// The pull Secret of a Pooler gets the default and mandatory metadata and
// the rules of the Pooler for the Secrets, and follows a change of them
var _ = Describe("The metadata of the pull Secret of a Pooler", func() {
	var env *testingEnvironment

	BeforeEach(func() {
		env = buildTestEnvironment()
		previous := configuration.Current
		DeferCleanup(func() { configuration.Current = previous })
	})

	It("follows the settings and the rules for the Secrets", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		conf := configuration.NewConfiguration()
		conf.OperatorNamespace = namespace
		conf.OperatorPullSecretName = "operator-pull"
		configuration.Current = conf
		Expect(env.client.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "operator-pull", Namespace: namespace},
			Data:       map[string][]byte{".dockerconfigjson": []byte("{}")},
			Type:       corev1.SecretTypeDockerConfigJson,
		})).To(Succeed())
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)

		pullSecret := func() corev1.Secret {
			name, err := env.poolerReconciler.ensureServiceAccountPullSecret(ctx, pooler, conf)
			Expect(err).ToNot(HaveOccurred())
			var secret corev1.Secret
			Expect(env.client.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, &secret)).To(Succeed())
			return secret
		}

		conf.DefaultMetadata = `[` +
			`{"targets": ["secrets"], "annotations": {"example.com/owner": "platform"}},` +
			`{"targets": ["poolerPods"], "annotations": {"example.com/pods": "x"}}` +
			`]`
		Expect(conf.ParseDefaultAndMandatoryMetadata()).To(Succeed())
		created := pullSecret()
		Expect(created.Annotations).To(HaveKeyWithValue("example.com/owner", "platform"))
		Expect(created.Annotations).NotTo(HaveKey("example.com/pods"))

		// Up to date: no patch
		Expect(pullSecret().ResourceVersion).To(Equal(created.ResourceVersion))

		// A rule of the Pooler wins over a default value, and reaches the
		// existing Secret
		pooler.Spec.MetadataPropagation = []apiv1.MetadataPropagationRule{{
			Targets:     []apiv1.MetadataPropagationTarget{"secrets"},
			Labels:      map[string]string{"example.com/tier": "pooler"},
			Annotations: map[string]string{"example.com/owner": "pooler"},
		}}
		updated := pullSecret()
		Expect(updated.Labels).To(HaveKeyWithValue("example.com/tier", "pooler"))
		Expect(updated.Annotations).To(HaveKeyWithValue("example.com/owner", "pooler"))

		// A mandatory value wins over the rule of the Pooler
		conf.MandatoryMetadata = `[{"targets": ["all"], "annotations": {"example.com/owner": "finance"}}]`
		Expect(conf.ParseDefaultAndMandatoryMetadata()).To(Succeed())
		Expect(pullSecret().Annotations).To(HaveKeyWithValue("example.com/owner", "finance"))
	})
})

// The ServiceAccount the operator creates for a Pooler follows the rules for
// every object, as that of a Cluster does; a ServiceAccount named in the
// Pooler is never changed
var _ = Describe("The metadata of the ServiceAccount of a Pooler", func() {
	var env *testingEnvironment

	BeforeEach(func() {
		env = buildTestEnvironment()
		previous := configuration.Current
		configuration.Current = configuration.NewConfiguration()
		DeferCleanup(func() { configuration.Current = previous })
	})

	It("follows the rules for all on an existing ServiceAccount", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Cluster: cluster}
		key := types.NamespacedName{Name: pooler.Name, Namespace: namespace}

		Expect(env.poolerReconciler.updateServiceAccount(ctx, pooler, res)).To(Succeed())
		var created corev1.ServiceAccount
		Expect(env.client.Get(ctx, key, &created)).To(Succeed())
		Expect(created.Labels).NotTo(HaveKey("example.com/tier"))

		pooler.Spec.MetadataPropagation = []apiv1.MetadataPropagationRule{{
			Targets: []apiv1.MetadataPropagationTarget{"all"},
			Labels:  map[string]string{"example.com/tier": "pooler"},
		}}
		res.ServiceAccount = created.DeepCopy()
		Expect(env.poolerReconciler.updateServiceAccount(ctx, pooler, res)).To(Succeed())
		var updated corev1.ServiceAccount
		Expect(env.client.Get(ctx, key, &updated)).To(Succeed())
		Expect(updated.Labels).To(HaveKeyWithValue("example.com/tier", "pooler"))

		// Up to date: no patch
		res.ServiceAccount = updated.DeepCopy()
		Expect(env.poolerReconciler.updateServiceAccount(ctx, pooler, res)).To(Succeed())
		var again corev1.ServiceAccount
		Expect(env.client.Get(ctx, key, &again)).To(Succeed())
		Expect(again.ResourceVersion).To(Equal(updated.ResourceVersion))
	})

	// The Role and the RoleBinding of the Pooler follow a rule added after
	// their creation, as its ServiceAccount does
	It("follows the rules for all on an existing Role and RoleBinding", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		res := &poolerManagedResources{Cluster: cluster}
		key := types.NamespacedName{Name: pooler.Name, Namespace: namespace}

		Expect(env.poolerReconciler.updateRBAC(ctx, pooler, res)).To(Succeed())
		var role rbacv1.Role
		var roleBinding rbacv1.RoleBinding
		Expect(env.client.Get(ctx, key, &role)).To(Succeed())
		Expect(env.client.Get(ctx, key, &roleBinding)).To(Succeed())
		Expect(role.Labels).NotTo(HaveKey("example.com/tier"))

		pooler.Spec.MetadataPropagation = []apiv1.MetadataPropagationRule{{
			Targets: []apiv1.MetadataPropagationTarget{"all"},
			Labels:  map[string]string{"example.com/tier": "pooler"},
		}}
		res.Role, res.RoleBinding = role.DeepCopy(), roleBinding.DeepCopy()
		Expect(env.poolerReconciler.updateRBAC(ctx, pooler, res)).To(Succeed())
		Expect(env.client.Get(ctx, key, &role)).To(Succeed())
		Expect(env.client.Get(ctx, key, &roleBinding)).To(Succeed())
		Expect(role.Labels).To(HaveKeyWithValue("example.com/tier", "pooler"))
		Expect(roleBinding.Labels).To(HaveKeyWithValue("example.com/tier", "pooler"))

		// Up to date: no update
		res.Role, res.RoleBinding = role.DeepCopy(), roleBinding.DeepCopy()
		Expect(env.poolerReconciler.updateRBAC(ctx, pooler, res)).To(Succeed())
		var again rbacv1.Role
		Expect(env.client.Get(ctx, key, &again)).To(Succeed())
		Expect(again.ResourceVersion).To(Equal(role.ResourceVersion))
	})

	It("never changes a ServiceAccount named in the Pooler", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pooler := newFakePooler(env.client, cluster)
		Expect(env.client.Create(ctx, &corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{Name: "custom", Namespace: namespace},
		})).To(Succeed())
		pooler.Spec.ServiceAccountName = "custom"
		pooler.Spec.MetadataPropagation = []apiv1.MetadataPropagationRule{{
			Targets: []apiv1.MetadataPropagationTarget{"all"},
			Labels:  map[string]string{"example.com/tier": "pooler"},
		}}

		Expect(env.poolerReconciler.updateServiceAccount(ctx, pooler, &poolerManagedResources{Cluster: cluster})).
			To(Succeed())
		var custom corev1.ServiceAccount
		Expect(env.client.Get(ctx, types.NamespacedName{Name: "custom", Namespace: namespace}, &custom)).To(Succeed())
		Expect(custom.Labels).To(BeEmpty())
	})
})
