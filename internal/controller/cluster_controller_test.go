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
	"sort"
	"time"

	cnpgTypes "github.com/cloudnative-pg/machinery/pkg/types"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	schemeBuilder "github.com/cloudnative-pg/cloudnative-pg/internal/scheme"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/postgres"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/reconciler/persistentvolumeclaim"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/specs"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("reconcilePods instance recreation while a PVC is terminating (#10985)", func() {
	var env *testingEnvironment
	var namespace string

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)
	})

	// Builds a 3-instance cluster with WAL storage where instance serial 1 is
	// missing while instances 2 and 3 are up and reporting ready. This is the
	// state in which reconcilePods decides to recreate serial 1.
	newRecreatingCluster := func(ctx SpecContext) (*apiv1.Cluster, *managedResources, postgres.PostgresqlStatusList) {
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.WalStorage = &apiv1.StorageConfiguration{Size: "1G"}
		})
		cluster.Status.Instances = 2
		cluster.Status.ReadyInstances = 2
		cluster.Status.InstanceNames = []string{
			specs.GetInstanceName(cluster.Name, 2),
			specs.GetInstanceName(cluster.Name, 3),
		}

		readyPod := func(serial int) *corev1.Pod {
			pod, err := specs.NewInstance(ctx, *cluster, serial, true)
			Expect(err).ToNot(HaveOccurred())
			pod.Status = corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			}
			return pod
		}
		pod2 := readyPod(2)
		pod3 := readyPod(3)

		resources := &managedResources{
			instances: corev1.PodList{Items: []corev1.Pod{*pod2, *pod3}},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{Pod: pod2, IsPodReady: true},
				{Pod: pod3, IsPodReady: true, IsPrimary: true},
			},
		}
		return cluster, resources, statusList
	}

	It("creates the join Job when no previous PVC is terminating", func(ctx SpecContext) {
		cluster, resources, statusList := newRecreatingCluster(ctx)

		res, err := env.clusterReconciler.reconcilePods(ctx, cluster, resources, statusList)
		Expect(err).To(MatchError(ErrNextLoop))
		Expect(res.RequeueAfter).To(Equal(30 * time.Second))

		var jobs batchv1.JobList
		Expect(env.client.List(ctx, &jobs)).To(Succeed())
		Expect(jobs.Items).To(HaveLen(1), "the join Job for the recreated instance should have been created")
	})

	It("defers recreation while a previous PVC for the same serial is still terminating", func(ctx SpecContext) {
		cluster, resources, statusList := newRecreatingCluster(ctx)
		// The WAL PVC of serial 1 has not finished terminating yet.
		resources.pvcs = corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:              specs.GetInstanceName(cluster.Name, 1) + apiv1.WalArchiveVolumeSuffix,
					Namespace:         namespace,
					DeletionTimestamp: ptr.To(metav1.Now()),
				},
			},
		}}

		res, err := env.clusterReconciler.reconcilePods(ctx, cluster, resources, statusList)
		Expect(err).To(MatchError(ErrNextLoop))
		Expect(res.RequeueAfter).To(Equal(time.Second))

		var jobs batchv1.JobList
		Expect(env.client.List(ctx, &jobs)).To(Succeed())
		Expect(jobs.Items).To(BeEmpty(), "no join Job should be created while the previous PVC is terminating")
	})
})

var _ = Describe("ensureInstancesAreCreated reattachment while a PVC is terminating (#10985)", func() {
	var env *testingEnvironment
	var namespace string

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)
	})

	It("defers reattaching a Pod while one of the instance's PVCs is still terminating", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.WalStorage = &apiv1.StorageConfiguration{Size: "1G"}
		})
		cluster.Status.ReadyInstances = 2

		readyPod := func(serial int) *corev1.Pod {
			pod, err := specs.NewInstance(ctx, *cluster, serial, true)
			Expect(err).ToNot(HaveOccurred())
			pod.Status = corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			}
			return pod
		}
		pod1, pod2 := readyPod(1), readyPod(2)

		// Instance 3 has a podless data PVC (so it is a candidate for
		// reattachment) while its WAL PVC is still terminating.
		thirdGroup := newFakePVC(env.client, cluster, 3, persistentvolumeclaim.StatusReady)
		walName := specs.GetInstanceName(cluster.Name, 3) + apiv1.WalArchiveVolumeSuffix
		for i := range thirdGroup {
			if thirdGroup[i].Name == walName {
				thirdGroup[i].DeletionTimestamp = ptr.To(metav1.Now())
			}
		}
		cluster.Status.UnusablePVC = []string{specs.GetInstanceName(cluster.Name, 3)}

		resources := &managedResources{
			instances: corev1.PodList{Items: []corev1.Pod{*pod1, *pod2}},
			pvcs:      corev1.PersistentVolumeClaimList{Items: thirdGroup},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{Pod: pod1, IsPodReady: true, IsPrimary: true},
				{Pod: pod2, IsPodReady: true},
			},
		}

		res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster, resources, statusList)
		Expect(err).To(MatchError(ErrNextLoop))
		Expect(res.RequeueAfter).To(Equal(time.Second))

		var pods corev1.PodList
		Expect(env.client.List(ctx, &pods)).To(Succeed())
		Expect(pods.Items).To(BeEmpty(), "no Pod should be reattached while one of its PVCs is terminating")
	})
})

var _ = Describe("ensureInstancesAreCreated reattachment gate and fenced instances", func() {
	var env *testingEnvironment
	var namespace string

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)
	})

	readyPod := func(ctx SpecContext, cluster *apiv1.Cluster, serial int) *corev1.Pod {
		pod, err := specs.NewInstance(ctx, *cluster, serial, true)
		Expect(err).ToNot(HaveOccurred())
		pod.Status = corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		}
		return pod
	}

	notReadyPod := func(ctx SpecContext, cluster *apiv1.Cluster, serial int) *corev1.Pod {
		pod, err := specs.NewInstance(ctx, *cluster, serial, true)
		Expect(err).ToNot(HaveOccurred())
		pod.Status = corev1.PodStatus{Phase: corev1.PodRunning}
		return pod
	}

	It("reattaches a missing pod while another instance is fenced", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.Instances = 3
		})
		cluster.Status.ReadyInstances = 1

		primaryPod := readyPod(ctx, cluster, 1)
		fencedPod := notReadyPod(ctx, cluster, 2)

		// Instance 3's pod is missing: it is the candidate for reattachment.
		thirdGroup := newFakePVC(env.client, cluster, 3, persistentvolumeclaim.StatusReady)
		cluster.Status.UnusablePVC = []string{specs.GetInstanceName(cluster.Name, 3)}

		resources := &managedResources{
			instances: corev1.PodList{Items: []corev1.Pod{*primaryPod, *fencedPod}},
			pvcs:      corev1.PersistentVolumeClaimList{Items: thirdGroup},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{Pod: primaryPod, IsPodReady: true, IsPrimary: true},
				{Pod: fencedPod, IsPodReady: false, MightBeUnavailable: true, IsFenced: true},
			},
		}

		res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster, resources, statusList)
		Expect(err).ToNot(HaveOccurred())
		Expect(res).To(Equal(reconcile.Result{RequeueAfter: time.Second}))

		var pods corev1.PodList
		Expect(env.client.List(ctx, &pods)).To(Succeed())
		Expect(pods.Items).To(HaveLen(1), "the missing instance's Pod should have been reattached")
	})

	It("still defers reattachment for a non-fenced instance mid-restart", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.Instances = 3
		})
		cluster.Status.ReadyInstances = 1

		primaryPod := readyPod(ctx, cluster, 1)
		restartingPod := notReadyPod(ctx, cluster, 2)

		thirdGroup := newFakePVC(env.client, cluster, 3, persistentvolumeclaim.StatusReady)
		cluster.Status.UnusablePVC = []string{specs.GetInstanceName(cluster.Name, 3)}

		resources := &managedResources{
			instances: corev1.PodList{Items: []corev1.Pod{*primaryPod, *restartingPod}},
			pvcs:      corev1.PersistentVolumeClaimList{Items: thirdGroup},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{Pod: primaryPod, IsPodReady: true, IsPrimary: true},
				{Pod: restartingPod, IsPodReady: false, MightBeUnavailable: true},
			},
		}

		res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster, resources, statusList)
		Expect(err).To(MatchError(ErrNextLoop))
		Expect(res.RequeueAfter).To(Equal(time.Second))

		var pods corev1.PodList
		Expect(env.client.List(ctx, &pods)).To(Succeed())
		Expect(pods.Items).To(BeEmpty(), "no Pod should be reattached while a non-fenced instance is mid-restart")
	})
})

var _ = Describe("ensureInstancesAreCreated recovers a lost first-primary bootstrap Job (#11036)", func() {
	var env *testingEnvironment
	var namespace string

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)
	})

	It("recreates the initdb Job reusing serial 1 when the primary PVC is stuck initializing", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.Instances = 1
		})

		// The first-primary bootstrap created the data PVC for serial 1 and patched
		// the cluster status (TargetPrimary set, Instances flipped to 1) but lost the
		// optimistic lock before creating the initdb Job: no Pod and no Job exist.
		primaryName := specs.GetInstanceName(cluster.Name, 1)
		cluster.Status.Instances = 1
		cluster.Status.ReadyInstances = 0
		cluster.Status.InstanceNames = []string{primaryName}
		cluster.Status.TargetPrimary = primaryName
		cluster.Status.DanglingPVC = []string{primaryName}

		pvcGroup := newFakePVC(env.client, cluster, 1, persistentvolumeclaim.StatusInitializing)

		resources := &managedResources{
			pvcs: corev1.PersistentVolumeClaimList{Items: pvcGroup},
		}
		statusList := postgres.PostgresqlStatusList{}

		res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster, resources, statusList)
		Expect(err).To(MatchError(ErrNextLoop))
		Expect(res.RequeueAfter).To(Equal(time.Second))

		var jobs batchv1.JobList
		Expect(env.client.List(ctx, &jobs)).To(Succeed())
		Expect(jobs.Items).To(HaveLen(1), "the bootstrap Job for serial 1 should have been recreated")
		Expect(jobs.Items[0].Labels[utils.InstanceNameLabelName]).To(Equal(primaryName))

		// No serial-2 instance or PVC must be created: the existing serial must be reused.
		var pvcs corev1.PersistentVolumeClaimList
		Expect(env.client.List(ctx, &pvcs)).To(Succeed())
		for _, pvc := range pvcs.Items {
			serial, serr := specs.GetNodeSerial(pvc.ObjectMeta)
			Expect(serr).ToNot(HaveOccurred())
			Expect(serial).To(Equal(1), "no PVC for a different serial should have been created")
		}

		var pods corev1.PodList
		Expect(env.client.List(ctx, &pods)).To(Succeed())
		Expect(pods.Items).To(BeEmpty(), "no Pod should be created while the PVC is still initializing")
	})

	It("waits instead of recreating the init Job when one already exists", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace, func(c *apiv1.Cluster) {
			c.Spec.Instances = 1
		})

		primaryName := specs.GetInstanceName(cluster.Name, 1)
		cluster.Status.Instances = 1
		cluster.Status.ReadyInstances = 0
		cluster.Status.InstanceNames = []string{primaryName}
		cluster.Status.TargetPrimary = primaryName
		cluster.Status.DanglingPVC = []string{primaryName}

		// The initializing PVC already has its bootstrap Job: the recovery path
		// must defer to the regular wait, not create a second Job.
		pvcGroup := newFakePVC(env.client, cluster, 1, persistentvolumeclaim.StatusInitializing)
		existingJob := specs.CreatePrimaryJobViaInitdb(*cluster, 1)
		cluster.SetInheritedDataAndOwnership(&existingJob.ObjectMeta)

		resources := &managedResources{
			pvcs: corev1.PersistentVolumeClaimList{Items: pvcGroup},
			jobs: batchv1.JobList{Items: []batchv1.Job{*existingJob}},
		}
		statusList := postgres.PostgresqlStatusList{}

		res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster, resources, statusList)
		Expect(err).To(MatchError(ErrNextLoop))
		Expect(res.RequeueAfter).To(Equal(time.Second))

		var jobs batchv1.JobList
		Expect(env.client.List(ctx, &jobs)).To(Succeed())
		Expect(jobs.Items).To(BeEmpty(), "the pre-existing Job lives only in resources, none should be created")
	})
})

var _ = Describe("Filtering cluster", func() {
	metrics := make(map[string]string, 1)
	metrics["a-secret"] = "test-version"

	cluster := apiv1.Cluster{
		Spec: apiv1.ClusterSpec{
			ImageName: "postgres:13.0",
		},
		Status: apiv1.ClusterStatus{
			SecretsResourceVersion:   apiv1.SecretsResourceVersion{Metrics: metrics},
			ConfigMapResourceVersion: apiv1.ConfigMapResourceVersion{Metrics: metrics},
		},
	}

	items := []apiv1.Cluster{cluster}
	clusterList := apiv1.ClusterList{Items: items}

	It("using a secret", func() {
		secret := corev1.Secret{}
		secret.Name = "a-secret"
		req := filterClustersUsingSecret(clusterList, &secret)
		Expect(req).ToNot(BeNil())
	})

	It("using a config map", func() {
		configMap := corev1.ConfigMap{}
		configMap.Name = "a-secret"
		req := filterClustersUsingConfigMap(clusterList, &configMap)
		Expect(req).ToNot(BeNil())
	})
})

var _ = Describe("Updating target primary", func() {
	var env *testingEnvironment
	BeforeEach(func() {
		env = buildTestEnvironment()
	})

	It("selects the new target primary right away", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)

		By("creating the cluster resources")
		jobs := generateFakeInitDBJobs(env.client, cluster)
		instances := generateFakeClusterPods(env.client, cluster, true)
		pvc := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)

		managedResources := &managedResources{
			nodes:     nil,
			instances: corev1.PodList{Items: instances},
			pvcs:      corev1.PersistentVolumeClaimList{Items: pvc},
			jobs:      batchv1.JobList{Items: jobs},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  true,
					Pod:         &instances[1],
				},
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  true,
					Pod:         &instances[2],
				},
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  false,
					Pod:         &instances[0],
				},
			},
		}

		By("creating the status list from the cluster pods", func() {
			cluster.Status.TargetPrimary = instances[0].Name
		})

		By("updating target primary pods for the cluster", func() {
			selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryFromPods(
				ctx,
				cluster,
				statusList,
				managedResources,
			)

			Expect(err).ToNot(HaveOccurred())
			Expect(selectedPrimary).To(Equal(statusList.Items[0].Pod.Name))
		})
	})

	It("it should wait the failover delay to select the new target primary", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace, func(cluster *apiv1.Cluster) {
			cluster.Spec.FailoverDelay = 2
		})

		By("creating the cluster resources")
		jobs := generateFakeInitDBJobs(env.client, cluster)
		instances := generateFakeClusterPods(env.client, cluster, true)
		pvc := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)

		managedResources := &managedResources{
			nodes:     nil,
			instances: corev1.PodList{Items: instances},
			pvcs:      corev1.PersistentVolumeClaimList{Items: pvc},
			jobs:      batchv1.JobList{Items: jobs},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  false,
					IsPrimary:   false,
					Pod:         &instances[0],
				},
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  true,
					IsPrimary:   true,
					Pod:         &instances[1],
				},
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  true,
					Pod:         &instances[2],
				},
			},
		}

		sort.Sort(&statusList)

		By("creating the status list from the cluster pods", func() {
			cluster.Status.TargetPrimary = instances[0].Name
			cluster.Status.CurrentPrimary = instances[0].Name
		})

		By("returning the ErrWaitingOnFailOverDelay when first detecting the failure", func() {
			selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForNonReplicaCluster(
				ctx,
				cluster,
				statusList,
				managedResources,
			)

			Expect(err).To(HaveOccurred())
			Expect(err).To(Equal(ErrWaitingOnFailOverDelay))
			Expect(selectedPrimary).To(Equal(""))
		})

		By("eventually updating the primary pod once the delay is elapsed", func() {
			Eventually(func(g Gomega) {
				selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForNonReplicaCluster(
					ctx,
					cluster,
					statusList,
					managedResources,
				)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(selectedPrimary).To(Equal(statusList.Items[0].Pod.Name))
			}).WithTimeout(5 * time.Second).Should(Succeed())
		})
	})

	It("does not elect a fenced instance when it is the only remaining candidate", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace, func(cluster *apiv1.Cluster) {
			cluster.Spec.Instances = 2
		})

		By("creating the cluster resources")
		jobs := generateFakeInitDBJobs(env.client, cluster)
		instances := generateFakeClusterPods(env.client, cluster, true)
		pvc := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)

		managedResources := &managedResources{
			nodes:     nil,
			instances: corev1.PodList{Items: instances},
			pvcs:      corev1.PersistentVolumeClaimList{Items: pvc},
			jobs:      batchv1.JobList{Items: jobs},
		}

		By("fencing the only remaining replica", func() {
			_, err := utils.AddFencedInstance(instances[1].Name, cluster)
			Expect(err).ToNot(HaveOccurred())
		})

		By("simulating a failover already in progress after the old primary disappeared", func() {
			cluster.Status.CurrentPrimary = instances[0].Name
			cluster.Status.TargetPrimary = apiv1.PendingFailoverMarker
		})

		// The old primary is gone from the reported status: the fenced replica
		// is the only entry left to consider. This is the steady-state shape of
		// a fenced instance rather than a freshly fenced one: PostgreSQL is
		// shut down, so the status query never filled the LSNs in, the pod is
		// not Ready, and the connection error arrives masked, which is what
		// makes HasHTTPStatus report true and hides the outage from the
		// election.
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					IsPodReady:                    false,
					MightBeUnavailable:            true,
					MightBeUnavailableMaskedError: "dial tcp: connect: connection refused",
					IsFenced:                      true,
					Pod:                           &instances[1],
				},
			},
		}

		selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForNonReplicaCluster(
			ctx,
			cluster,
			statusList,
			managedResources,
		)

		Expect(err).ToNot(HaveOccurred())
		Expect(selectedPrimary).To(BeEmpty())
		Expect(cluster.Status.TargetPrimary).To(Equal(apiv1.PendingFailoverMarker))
	})

	It("skips a fenced instance and elects the healthy replica even if the fenced one sorts first", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)

		By("creating the cluster resources")
		jobs := generateFakeInitDBJobs(env.client, cluster)
		instances := generateFakeClusterPods(env.client, cluster, true)
		pvc := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)

		managedResources := &managedResources{
			nodes:     nil,
			instances: corev1.PodList{Items: instances},
			pvcs:      corev1.PersistentVolumeClaimList{Items: pvc},
			jobs:      batchv1.JobList{Items: jobs},
		}

		By("fencing the replica that sorts first in the status list", func() {
			_, err := utils.AddFencedInstance(instances[1].Name, cluster)
			Expect(err).ToNot(HaveOccurred())
		})

		By("simulating a failover already in progress after the old primary disappeared", func() {
			cluster.Status.CurrentPrimary = instances[0].Name
			cluster.Status.TargetPrimary = apiv1.PendingFailoverMarker
		})

		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  true,
					IsFenced:    true,
					Pod:         &instances[1], // fenced, built first
				},
				{
					CurrentLsn:  cnpgTypes.LSN("0/0"),
					ReceivedLsn: cnpgTypes.LSN("0/0"),
					ReplayLsn:   cnpgTypes.LSN("0/0"),
					IsPodReady:  true,
					Pod:         &instances[2], // healthy, built second
				},
			},
		}
		// Mirrors what GetStatusFromInstances does before the election ever
		// sees the list: sort pushes the fenced instance to the tail.
		sort.Sort(&statusList)

		selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForNonReplicaCluster(
			ctx,
			cluster,
			statusList,
			managedResources,
		)

		Expect(err).ToNot(HaveOccurred())
		Expect(selectedPrimary).To(Equal(instances[2].Name))
		Expect(cluster.Status.TargetPrimary).To(Equal(instances[2].Name))
	})

	It("Issue #1783: ensure that the scale-down behaviour remain consistent", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace, func(cluster *apiv1.Cluster) {
			cluster.Spec.Instances = 2
			cluster.Status.ReadyInstances = 2
		})

		By("creating the cluster resources")
		jobs := generateFakeInitDBJobs(env.client, cluster)
		instances := generateFakeClusterPods(env.client, cluster, true)
		pvcs := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)
		thirdInstancePVCGroup := newFakePVC(env.client, cluster, 3, persistentvolumeclaim.StatusReady)
		pvcs = append(pvcs, thirdInstancePVCGroup...)

		cluster.Status.DanglingPVC = append(cluster.Status.DanglingPVC, thirdInstancePVCGroup[0].Name)

		managedResources := &managedResources{
			nodes:     nil,
			instances: corev1.PodList{Items: instances},
			pvcs:      corev1.PersistentVolumeClaimList{Items: pvcs},
			jobs:      batchv1.JobList{Items: jobs},
		}
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					CurrentLsn:         cnpgTypes.LSN("0/0"),
					ReceivedLsn:        cnpgTypes.LSN("0/0"),
					ReplayLsn:          cnpgTypes.LSN("0/0"),
					IsPodReady:         true,
					IsPrimary:          false,
					Pod:                &instances[0],
					MightBeUnavailable: false,
				},
				{
					CurrentLsn:         cnpgTypes.LSN("0/0"),
					ReceivedLsn:        cnpgTypes.LSN("0/0"),
					ReplayLsn:          cnpgTypes.LSN("0/0"),
					IsPodReady:         true,
					IsPrimary:          true,
					Pod:                &instances[1],
					MightBeUnavailable: false,
				},
			},
		}

		By("triggering ensureInstancesAreCreated", func() {
			res, err := env.clusterReconciler.ensureInstancesAreCreated(ctx, cluster, managedResources, statusList)
			Expect(err).ToNot(HaveOccurred())
			Expect(res).To(Equal(reconcile.Result{RequeueAfter: time.Second}))
		})

		By("checking that the third instance exists even if the cluster has two instances", func() {
			var expectedPod corev1.Pod
			instanceName := specs.GetInstanceName(cluster.Name, 3)
			err := env.clusterReconciler.Get(ctx, types.NamespacedName{
				Name:      instanceName,
				Namespace: cluster.Namespace,
			}, &expectedPod)
			Expect(err).ToNot(HaveOccurred())
		})
	})

	It("Issue #9786: findInstancePodToCreate selects podless resizing PVC classified as dangling by EnrichStatus",
		func(ctx SpecContext) {
			namespace := newFakeNamespace(env.client)
			cluster := newFakeCNPGCluster(env.client, namespace, func(cluster *apiv1.Cluster) {
				cluster.Spec.Instances = 2
				cluster.Status.ReadyInstances = 1
			})

			By("creating cluster PVCs and marking them as resizing")
			pvcs := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)
			for i := range pvcs {
				pvcs[i].Status.Phase = corev1.ClaimBound
				pvcs[i].Status.Conditions = append(pvcs[i].Status.Conditions, corev1.PersistentVolumeClaimCondition{
					Type:   corev1.PersistentVolumeClaimResizing,
					Status: corev1.ConditionTrue,
				})
			}

			By("creating a pod for instance 1 only (instance 2's pod was deleted during rolling update)")
			pod1, err := specs.NewInstance(ctx, *cluster, 1, true)
			Expect(err).ToNot(HaveOccurred())
			cluster.SetInheritedDataAndOwnership(&pod1.ObjectMeta)
			Expect(env.client.Create(ctx, pod1)).To(Succeed())
			pod1.Status = corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.ContainersReady, Status: corev1.ConditionTrue},
				},
			}

			By("running EnrichStatus to classify PVCs")
			persistentvolumeclaim.EnrichStatus(ctx, cluster, []corev1.Pod{*pod1}, []batchv1.Job{}, pvcs)
			instance2Name := specs.GetInstanceName(cluster.Name, 2)
			Expect(cluster.Status.ResizingPVC).Should(HaveLen(1))
			Expect(cluster.Status.DanglingPVC).Should(Equal([]string{instance2Name}))

			By("verifying findInstancePodToCreate selects the dangling instance for pod creation")
			statusList := postgres.PostgresqlStatusList{
				Items: []postgres.PostgresqlStatus{
					{
						IsPodReady: true,
						IsPrimary:  true,
						Pod:        pod1,
					},
				},
			}
			instanceToCreate, err := findInstancePodToCreate(ctx, cluster, statusList, pvcs)
			Expect(err).ToNot(HaveOccurred())
			Expect(instanceToCreate).ToNot(BeNil())
			Expect(instanceToCreate.Name).To(Equal(instance2Name))
		})
})

var _ = Describe("Updating the designated primary of a replica cluster", func() {
	var env *testingEnvironment
	BeforeEach(func() {
		env = buildTestEnvironment()
	})

	newReplicaCluster := func(namespace string) *apiv1.Cluster {
		return newFakeCNPGCluster(env.client, namespace, func(cluster *apiv1.Cluster) {
			cluster.Spec.ReplicaCluster = &apiv1.ReplicaClusterConfiguration{
				Source:  "source-cluster",
				Enabled: ptr.To(true),
			}
		})
	}

	buildResources := func(cluster *apiv1.Cluster) (*managedResources, []corev1.Pod) {
		jobs := generateFakeInitDBJobs(env.client, cluster)
		instances := generateFakeClusterPods(env.client, cluster, true)
		pvc := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)

		return &managedResources{
			nodes:     nil,
			instances: corev1.PodList{Items: instances},
			pvcs:      corev1.PersistentVolumeClaimList{Items: pvc},
			jobs:      batchv1.JobList{Items: jobs},
		}, instances
	}

	It("skips a fenced instance and elects the healthy one behind it", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newReplicaCluster(namespace)
		Expect(cluster.IsReplica()).To(BeTrue())

		managedResources, instances := buildResources(cluster)

		By("fencing the instance that comes first in the status list", func() {
			_, err := utils.AddFencedInstance(instances[1].Name, cluster)
			Expect(err).ToNot(HaveOccurred())
		})

		cluster.Status.CurrentPrimary = instances[0].Name
		cluster.Status.TargetPrimary = instances[0].Name

		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					IsPodReady: true,
					IsFenced:   true,
					Pod:        &instances[1], // fenced, built first
				},
				{
					IsPodReady: true,
					Pod:        &instances[2], // healthy, built second
				},
			},
		}
		// Mirrors what GetStatusFromInstances does before the election ever
		// sees the list: sort pushes the fenced instance to the tail.
		sort.Sort(&statusList)

		selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForReplicaCluster(
			ctx,
			cluster,
			statusList,
			managedResources,
		)

		Expect(err).ToNot(HaveOccurred())
		Expect(selectedPrimary).To(Equal(instances[2].Name))
		Expect(cluster.Status.TargetPrimary).To(Equal(instances[2].Name))
	})

	It("does not elect anyone when every remaining instance is fenced", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newReplicaCluster(namespace)

		managedResources, instances := buildResources(cluster)

		By("fencing the only instance left to consider", func() {
			_, err := utils.AddFencedInstance(instances[1].Name, cluster)
			Expect(err).ToNot(HaveOccurred())
		})

		cluster.Status.CurrentPrimary = instances[0].Name
		cluster.Status.TargetPrimary = instances[0].Name

		// The steady-state shape of a fenced instance: PostgreSQL is shut down,
		// the pod is not Ready, and the connection error arrives masked, so the
		// status carries no error at all.
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					IsPodReady:                    false,
					MightBeUnavailable:            true,
					MightBeUnavailableMaskedError: "dial tcp: connect: connection refused",
					IsFenced:                      true,
					Pod:                           &instances[1],
				},
			},
		}

		selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForReplicaCluster(
			ctx,
			cluster,
			statusList,
			managedResources,
		)

		Expect(err).ToNot(HaveOccurred())
		Expect(selectedPrimary).To(BeEmpty())
		Expect(cluster.Status.TargetPrimary).To(Equal(instances[0].Name))
	})

	It("does not elect a candidate that is not reporting its status", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newReplicaCluster(namespace)

		managedResources, instances := buildResources(cluster)

		cluster.Status.CurrentPrimary = instances[0].Name
		cluster.Status.TargetPrimary = instances[0].Name

		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					IsPodReady: true,
					Error:      fmt.Errorf("status endpoint unreachable"),
					Pod:        &instances[1],
				},
			},
		}

		selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForReplicaCluster(
			ctx,
			cluster,
			statusList,
			managedResources,
		)

		Expect(err).ToNot(HaveOccurred())
		Expect(selectedPrimary).To(BeEmpty())
		Expect(cluster.Status.TargetPrimary).To(Equal(instances[0].Name))
	})

	It("elects the first instance in the list when nothing is fenced", func(ctx SpecContext) {
		namespace := newFakeNamespace(env.client)
		cluster := newReplicaCluster(namespace)

		managedResources, instances := buildResources(cluster)

		cluster.Status.CurrentPrimary = instances[0].Name
		cluster.Status.TargetPrimary = instances[0].Name

		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					IsPodReady: true,
					Pod:        &instances[1],
				},
				{
					IsPodReady: true,
					Pod:        &instances[2],
				},
			},
		}

		selectedPrimary, err := env.clusterReconciler.reconcileTargetPrimaryForReplicaCluster(
			ctx,
			cluster,
			statusList,
			managedResources,
		)

		Expect(err).ToNot(HaveOccurred())
		Expect(selectedPrimary).To(Equal(instances[1].Name))
		Expect(cluster.Status.TargetPrimary).To(Equal(instances[1].Name))
	})
})

var _ = Describe("isNodeUnschedulableOrBeingDrained", func() {
	node := &corev1.Node{}
	nodeUnschedulable := &corev1.Node{
		Spec: corev1.NodeSpec{
			Unschedulable: true,
		},
	}
	nodeTainted := &corev1.Node{
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{
					Key:    "karpenter.sh/disrupted",
					Effect: corev1.TaintEffectNoSchedule,
				},
			},
		},
	}
	nodeWithUnknownTaint := &corev1.Node{
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{
					Key:    "unknown.io/taint",
					Effect: corev1.TaintEffectPreferNoSchedule,
				},
			},
		},
	}

	DescribeTable(
		"it detects nodes that are unschedulable or being drained",
		func(node *corev1.Node, expected bool) {
			Expect(isNodeUnschedulableOrBeingDrained(node, configuration.DefaultDrainTaints)).To(Equal(expected))
		},
		Entry("plain node", node, false),
		Entry("node is unschedulable", nodeUnschedulable, true),
		Entry("node is tainted", nodeTainted, true),
		Entry("node has an unknown taint", nodeWithUnknownTaint, false),
	)
})

var _ = Describe("The node state of an instance per source", func() {
	const prefix = "bridge.example.com/"

	var env *testingEnvironment
	var cordonedNode, plainNode corev1.Node

	BeforeEach(func() {
		env = buildTestEnvironment()
		plainNode = corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "plain-node"}}
		cordonedNode = corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "cordoned-node"},
			Spec:       corev1.NodeSpec{Unschedulable: true},
		}
		Expect(env.client.Create(context.Background(), &plainNode)).To(Succeed())
		Expect(env.client.Create(context.Background(), &cordonedNode)).To(Succeed())
	})

	reconciler := func(source string) *ClusterReconciler {
		return &ClusterReconciler{
			Client:           env.client,
			drainTaints:      configuration.DefaultDrainTaints,
			nodeStatusSource: source,
			nodeStatus:       utils.NodeStatusReader{KeyPrefix: prefix, EvictionMaxAge: 10 * time.Minute},
		}
	}

	instance := func(nodeName string, labels, annotations map[string]string) *postgres.PostgresqlStatus {
		return &postgres.PostgresqlStatus{
			Node: nodeName,
			Pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "pg-1", Labels: labels, Annotations: annotations},
				Spec:       corev1.PodSpec{NodeName: nodeName},
			},
		}
	}

	cordonedMark := map[string]string{prefix + "unschedulable": "true"}
	taintMark := map[string]string{prefix + "taints": `[{"key":"karpenter.sh/disrupted","effect":"NoSchedule"}]`}
	evictionMark := map[string]string{prefix + "eviction-requested": time.Now().Add(-time.Minute).Format(time.RFC3339)}
	staleEvictionMark := map[string]string{
		prefix + "eviction-requested": time.Now().Add(-time.Hour).Format(time.RFC3339),
	}

	DescribeTable("whether the node is cordoned or being drained",
		func(source, nodeName string, labels, annotations map[string]string, expected bool) {
			draining, err := reconciler(source).isInstanceOnDrainingNode(
				context.Background(), instance(nodeName, labels, annotations))
			Expect(err).ToNot(HaveOccurred())
			Expect(draining).To(Equal(expected))
		},
		Entry("api: the Node is read", configuration.NodeStatusSourceAPI, "cordoned-node", nil, nil, true),
		Entry("api: a plain Node", configuration.NodeStatusSourceAPI, "plain-node", nil, nil, false),
		Entry("api: the marks on the Pod do not count", configuration.NodeStatusSourceAPI, "plain-node",
			cordonedMark, taintMark, false),
		Entry("pods: the cordon mark", configuration.NodeStatusSourcePods, "plain-node", cordonedMark, nil, true),
		Entry("pods: the drain taint mark", configuration.NodeStatusSourcePods, "plain-node", nil, taintMark, true),
		Entry("pods: the Node does not count", configuration.NodeStatusSourcePods, "cordoned-node", nil, nil, false),
		Entry("none: nothing counts", configuration.NodeStatusSourceNone, "cordoned-node", cordonedMark, taintMark, false),
	)

	It("api: fails when the Node cannot be read", func() {
		_, err := reconciler(configuration.NodeStatusSourceAPI).isInstanceOnDrainingNode(
			context.Background(), instance("unknown-node", nil, nil))
		Expect(err).To(HaveOccurred())
	})

	It("pods: an instance without a Pod is not on a draining node", func() {
		draining, err := reconciler(configuration.NodeStatusSourcePods).isInstanceOnDrainingNode(
			context.Background(), &postgres.PostgresqlStatus{Node: "cordoned-node"})
		Expect(err).ToNot(HaveOccurred())
		Expect(draining).To(BeFalse())
	})

	DescribeTable("whether an eviction of the instance was requested",
		func(source string, annotations map[string]string, expected bool) {
			Expect(reconciler(source).isEvictionRequested(instance("plain-node", nil, annotations))).To(Equal(expected))
		},
		Entry("pods: a fresh request", configuration.NodeStatusSourcePods, evictionMark, true),
		Entry("pods: a request older than the maximum age", configuration.NodeStatusSourcePods, staleEvictionMark, false),
		Entry("pods: no request", configuration.NodeStatusSourcePods, nil, false),
		Entry("api: the mark does not count", configuration.NodeStatusSourceAPI, evictionMark, false),
		Entry("none: the mark does not count", configuration.NodeStatusSourceNone, evictionMark, false),
	)

	It("pods: an instance without a Pod has no eviction requested", func() {
		Expect(reconciler(configuration.NodeStatusSourcePods).isEvictionRequested(
			&postgres.PostgresqlStatus{Node: "plain-node"})).To(BeFalse())
	})
})

var _ = Describe("The new primary chosen when the primary leaves its node", func() {
	const prefix = "bridge.example.com/"

	var env *testingEnvironment
	var cluster *apiv1.Cluster

	BeforeEach(func(ctx SpecContext) {
		env = buildTestEnvironment()
		namespace := newFakeNamespace(env.client)
		cluster = newFakeCNPGCluster(env.client, namespace, func(cluster *apiv1.Cluster) {
			cluster.Spec.Instances = 3
		})
		cluster.Status.Instances = 3
		cluster.Status.ReadyInstances = 3
		cluster.Status.CurrentPrimary = cluster.Name + "-1"
		cluster.Status.TargetPrimary = cluster.Name + "-1"
		Expect(env.client.Status().Update(ctx, cluster)).To(Succeed())
	})

	reconciler := func(maxAge time.Duration) *ClusterReconciler {
		return &ClusterReconciler{
			Client:           env.client,
			Scheme:           env.scheme,
			Recorder:         record.NewFakeRecorder(10),
			drainTaints:      configuration.DefaultDrainTaints,
			nodeStatusSource: configuration.NodeStatusSourcePods,
			nodeStatus:       utils.NodeStatusReader{KeyPrefix: prefix, EvictionMaxAge: maxAge},
		}
	}

	evictionRequested := func(ago time.Duration) map[string]string {
		return map[string]string{prefix + "eviction-requested": time.Now().Add(-ago).Format(time.RFC3339)}
	}

	// instances builds the status of the three instances, the primary first,
	// each on its own node, ready and streaming, with the given annotations
	instances := func(annotations ...map[string]string) postgres.PostgresqlStatusList {
		var list postgres.PostgresqlStatusList
		for idx, podAnnotations := range annotations {
			name := fmt.Sprintf("%s-%d", cluster.Name, idx+1)
			list.Items = append(list.Items, postgres.PostgresqlStatus{
				Node:                fmt.Sprintf("node-%d", idx+1),
				IsPrimary:           idx == 0,
				IsPodReady:          true,
				IsWalReceiverActive: idx > 0,
				Pod: &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: cluster.Namespace, Annotations: podAnnotations},
					Spec:       corev1.PodSpec{NodeName: fmt.Sprintf("node-%d", idx+1)},
					Status: corev1.PodStatus{Conditions: []corev1.PodCondition{
						{Type: corev1.PodReady, Status: corev1.ConditionTrue},
					}},
				},
			})
		}
		return list
	}

	switchOver := func(ctx context.Context, r *ClusterReconciler, status postgres.PostgresqlStatusList) string {
		newPrimary, err := r.setPrimaryOnSchedulableNode(ctx, cluster, status, &status.Items[0], false,
			"An eviction of the current primary was requested", "an eviction of the primary instance was requested")
		Expect(err).ToNot(HaveOccurred())
		return newPrimary
	}

	It("skips a replica whose eviction was requested too", func(ctx SpecContext) {
		status := instances(evictionRequested(time.Minute), evictionRequested(time.Minute), nil)
		Expect(switchOver(ctx, reconciler(10*time.Minute), status)).To(Equal(cluster.Name + "-3"))
		Expect(cluster.Status.TargetPrimary).To(Equal(cluster.Name + "-3"))
	})

	// onPrimaryNode moves an instance to the node of the primary
	onPrimaryNode := func(status postgres.PostgresqlStatusList, idx int) {
		status.Items[idx].Node = status.Items[0].Node
		status.Items[idx].Pod.Spec.NodeName = status.Items[0].Node
	}

	It("switches over to a replica on the node of the primary, which is not drained", func(ctx SpecContext) {
		status := instances(evictionRequested(time.Minute), nil, evictionRequested(time.Minute))
		onPrimaryNode(status, 1)
		Expect(switchOver(ctx, reconciler(10*time.Minute), status)).To(Equal(cluster.Name + "-2"))
	})

	It("prefers a replica on another node to one on the node of the primary", func(ctx SpecContext) {
		status := instances(evictionRequested(time.Minute), nil, nil)
		onPrimaryNode(status, 1)
		Expect(switchOver(ctx, reconciler(10*time.Minute), status)).To(Equal(cluster.Name + "-3"))
	})

	It("waits for the replicas to leave a drained node", func(ctx SpecContext) {
		status := instances(nil, nil, nil)
		onPrimaryNode(status, 1)
		r := reconciler(10 * time.Minute)
		newPrimary, err := r.setPrimaryOnSchedulableNode(ctx, cluster, status, &status.Items[0], true,
			"Current primary is running on unschedulable node", "primary instance was running on unschedulable node")
		Expect(err).ToNot(HaveOccurred())
		Expect(newPrimary).To(BeEmpty())
	})

	It("skips a replica whose request never expires, with no maximum age", func(ctx SpecContext) {
		status := instances(evictionRequested(time.Minute), evictionRequested(48*time.Hour), nil)
		Expect(switchOver(ctx, reconciler(0), status)).To(Equal(cluster.Name + "-3"))
	})

	It("keeps a replica whose request is older than the maximum age", func(ctx SpecContext) {
		status := instances(evictionRequested(time.Minute), evictionRequested(time.Hour), nil)
		Expect(switchOver(ctx, reconciler(10*time.Minute), status)).To(Equal(cluster.Name + "-2"))
	})

	It("does not switch over when every replica has its eviction requested", func(ctx SpecContext) {
		status := instances(evictionRequested(time.Minute), evictionRequested(time.Minute),
			evictionRequested(48*time.Hour))
		Expect(switchOver(ctx, reconciler(0), status)).To(BeEmpty())
		Expect(cluster.Status.TargetPrimary).To(Equal(cluster.Name + "-1"))
	})
})

var _ = Describe("evaluatePodReadinessGuards", func() {
	const (
		primaryName    = "cluster-1"
		replicaName    = "cluster-2"
		newPrimaryName = "cluster-3"
	)

	var (
		env     *testingEnvironment
		cluster *apiv1.Cluster
	)

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace := newFakeNamespace(env.client)
		cluster = newFakeCNPGCluster(env.client, namespace)
	})

	errStatusFailing := fmt.Errorf("status endpoint failing")

	readyReportingReplica := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: replicaName}},
		IsPodReady: true,
	}
	readyReportingPrimary := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: primaryName}},
		IsPodReady: true,
	}
	readyErroringPrimary := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: primaryName}},
		IsPodReady: true,
		Error:      errStatusFailing,
	}
	unreadyErroringPrimary := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: primaryName}},
		IsPodReady: false,
		Error:      errStatusFailing,
	}
	readyErroringReplica := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: replicaName}},
		IsPodReady: true,
		Error:      errStatusFailing,
	}
	// kubeletStaleReporting is the "kubelet has not refreshed the probe yet"
	// shape: instance manager reports success (Error==nil, so HasHTTPStatus
	// returns true) but the pod is not yet Ready from the kubelet.
	kubeletStaleReporting := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: primaryName}},
		IsPodReady: false,
	}
	// kubeletStaleReportingFenced is the fenced steady state: same shape as
	// kubeletStaleReporting, but fenced. It must not be mistaken for the
	// transient "kubelet has not refreshed the probe yet" case above.
	kubeletStaleReportingFenced := kubeletStaleReporting
	kubeletStaleReportingFenced.IsFenced = true
	// fencedReplica has PostgreSQL down but its instance manager still
	// answers, so Error is nil, unlike unreadyErroringPrimary below.
	fencedReplica := postgres.PostgresqlStatus{
		Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: replicaName}},
		IsPodReady: false,
		IsFenced:   true,
	}

	// DescribeTable entries assert state (requeue vs. proceed) only. They also
	// regression-lock event absence: none of these scenarios should emit an
	// event. Event-emission assertions live in separate It blocks below — that
	// is why the "transient /pg/status failure" case (which fires + emits)
	// lives there rather than here.
	DescribeTable(
		"guards behaviour",
		func(ctx SpecContext, currentPrimary, targetPrimary string, items []postgres.PostgresqlStatus, requeue bool) {
			cluster.Status.CurrentPrimary = currentPrimary
			cluster.Status.TargetPrimary = targetPrimary

			result := env.clusterReconciler.evaluatePodReadinessGuards(
				ctx, cluster, postgres.PostgresqlStatusList{Items: items},
			)

			if requeue {
				Expect(result.RequeueAfter).To(Equal(10 * time.Second))
			} else {
				Expect(result.IsZero()).To(BeTrue())
			}

			fakeRecorder, ok := env.clusterReconciler.Recorder.(*record.FakeRecorder)
			Expect(ok).To(BeTrue())
			Expect(fakeRecorder.Events).ShouldNot(Receive(),
				"DescribeTable entries must not emit events; if a new branch needs one, add a dedicated It")
		},
		Entry("happy path: primary Ready and reporting, no guard fires",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{readyReportingPrimary, readyReportingReplica}, false),
		Entry("kubelet has not refreshed the readiness probe yet",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{kubeletStaleReporting, readyReportingReplica}, true),
		Entry("guard is scoped to steady-state (CurrentPrimary == TargetPrimary)",
			primaryName, newPrimaryName,
			[]postgres.PostgresqlStatus{readyReportingReplica, readyErroringPrimary}, false),
		Entry("bootstrap: no primary elected yet",
			"", "",
			[]postgres.PostgresqlStatus{}, false),
		Entry("primary absent from status list (defensive)",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{readyReportingReplica}, false),
		Entry("current primary set but target primary cleared: guard does not fire",
			primaryName, "",
			[]postgres.PostgresqlStatus{readyReportingPrimary, readyErroringReplica}, false),
		Entry("erroring replica with reporting primary does not fire the guard",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{readyReportingPrimary, readyErroringReplica}, false),
		Entry("primary unready and not reporting (genuine failover case)",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{readyReportingReplica, unreadyErroringPrimary}, false),
		Entry("empty status list",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{}, false),
		Entry("does not wait on the readiness probe of a fenced instance",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{kubeletStaleReportingFenced, readyReportingReplica}, false),
		Entry("does not wait on a fenced replica ahead of an erroring primary",
			primaryName, primaryName,
			[]postgres.PostgresqlStatus{fencedReplica, unreadyErroringPrimary}, false),
	)

	It("fires after the production sort pushes the erroring primary to the tail", func(ctx SpecContext) {
		// Build the list in "primary first" order as the instance manager
		// would populate it, then rely on PostgresqlStatusList.Less to push
		// the erroring primary to the tail. This locks the guard's
		// rationale against a regression in the sort.
		statusList := postgres.PostgresqlStatusList{
			Items: []postgres.PostgresqlStatus{
				{
					Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: primaryName}},
					IsPodReady: true,
					Error:      errStatusFailing,
				},
				{
					Pod:        &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: replicaName}},
					IsPodReady: true,
				},
			},
		}
		sort.Sort(&statusList)
		Expect(statusList.Items[0].Pod.Name).To(Equal(replicaName),
			"sort must push the erroring primary to the tail")

		cluster.Status.CurrentPrimary = primaryName
		cluster.Status.TargetPrimary = primaryName

		result := env.clusterReconciler.evaluatePodReadinessGuards(ctx, cluster, statusList)
		Expect(result.RequeueAfter).To(Equal(10 * time.Second))
	})

	It("emits a Warning event when the primary is Ready but /pg/status is failing", func(ctx SpecContext) {
		cluster.Status.CurrentPrimary = primaryName
		cluster.Status.TargetPrimary = primaryName

		result := env.clusterReconciler.evaluatePodReadinessGuards(
			ctx, cluster,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{
				readyReportingReplica, readyErroringPrimary,
			}},
		)
		Expect(result.RequeueAfter).To(Equal(10 * time.Second))

		fakeRecorder, ok := env.clusterReconciler.Recorder.(*record.FakeRecorder)
		Expect(ok).To(BeTrue(), "test environment must wire a FakeRecorder")

		var recorded string
		Eventually(fakeRecorder.Events, "1s").Should(Receive(&recorded))
		Expect(recorded).To(HavePrefix("Warning PrimaryStatusCheckFailed"))
		Expect(recorded).To(ContainSubstring(primaryName))
		Expect(recorded).To(ContainSubstring("See operator logs"))
	})

	It("does not emit an event on the kubelet-stale branch", func(ctx SpecContext) {
		cluster.Status.CurrentPrimary = primaryName
		cluster.Status.TargetPrimary = primaryName

		result := env.clusterReconciler.evaluatePodReadinessGuards(
			ctx, cluster,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{
				kubeletStaleReporting, readyReportingReplica,
			}},
		)
		Expect(result.RequeueAfter).To(Equal(10 * time.Second))

		fakeRecorder, ok := env.clusterReconciler.Recorder.(*record.FakeRecorder)
		Expect(ok).To(BeTrue())

		Expect(fakeRecorder.Events).ShouldNot(Receive(),
			"kubelet-stale branch must stay event-less to avoid noise")
	})
})

var _ = Describe("getPluginsNeededForReconcile", func() {
	ptrBool := func(b bool) *bool { return &b }

	It("returns an empty slice when no plugins or external clusters are configured", func() {
		cluster := &apiv1.Cluster{}
		Expect(getPluginsNeededForReconcile(cluster)).To(BeEmpty())
	})

	It("returns the names of enabled plugins from Spec.Plugins", func() {
		cluster := &apiv1.Cluster{
			Spec: apiv1.ClusterSpec{
				Plugins: []apiv1.PluginConfiguration{
					{Name: "plugin-a"},
					{Name: "plugin-b", Enabled: ptrBool(true)},
				},
			},
		}
		Expect(getPluginsNeededForReconcile(cluster)).
			To(ConsistOf("plugin-a", "plugin-b"))
	})

	It("skips plugins that are explicitly disabled", func() {
		cluster := &apiv1.Cluster{
			Spec: apiv1.ClusterSpec{
				Plugins: []apiv1.PluginConfiguration{
					{Name: "plugin-a"},
					{Name: "plugin-b", Enabled: ptrBool(false)},
				},
			},
		}
		Expect(getPluginsNeededForReconcile(cluster)).
			To(ConsistOf("plugin-a"))
	})

	It("includes plugins referenced by external clusters", func() {
		cluster := &apiv1.Cluster{
			Spec: apiv1.ClusterSpec{
				ExternalClusters: []apiv1.ExternalCluster{
					{
						Name:                "source",
						PluginConfiguration: &apiv1.PluginConfiguration{Name: "plugin-ext"},
					},
					{Name: "no-plugin"},
				},
			},
		}
		Expect(getPluginsNeededForReconcile(cluster)).
			To(ConsistOf("plugin-ext"))
	})

	It("merges plugins from Spec.Plugins and Spec.ExternalClusters", func() {
		cluster := &apiv1.Cluster{
			Spec: apiv1.ClusterSpec{
				Plugins: []apiv1.PluginConfiguration{
					{Name: "plugin-a"},
					{Name: "plugin-disabled", Enabled: ptrBool(false)},
				},
				ExternalClusters: []apiv1.ExternalCluster{
					{
						Name:                "source",
						PluginConfiguration: &apiv1.PluginConfiguration{Name: "plugin-ext"},
					},
				},
			},
		}
		Expect(getPluginsNeededForReconcile(cluster)).
			To(ConsistOf("plugin-a", "plugin-ext"))
	})

	It("excludes external-cluster plugins that are explicitly disabled", func() {
		// GetExternalClustersEnabledPluginNames honours
		// PluginConfiguration.Enabled, so a disabled plugin on an external
		// cluster does not contribute its name.
		cluster := &apiv1.Cluster{
			Spec: apiv1.ClusterSpec{
				ExternalClusters: []apiv1.ExternalCluster{
					{
						Name: "source",
						PluginConfiguration: &apiv1.PluginConfiguration{
							Name:    "plugin-ext",
							Enabled: ptrBool(false),
						},
					},
				},
			},
		}
		Expect(getPluginsNeededForReconcile(cluster)).To(BeEmpty())
	})

	It("deduplicates plugin names that appear in both Spec.Plugins and external clusters", func() {
		cluster := &apiv1.Cluster{
			Spec: apiv1.ClusterSpec{
				Plugins: []apiv1.PluginConfiguration{
					{Name: "plugin-shared"},
				},
				ExternalClusters: []apiv1.ExternalCluster{
					{
						Name:                "source",
						PluginConfiguration: &apiv1.PluginConfiguration{Name: "plugin-shared"},
					},
				},
			},
		}
		Expect(getPluginsNeededForReconcile(cluster)).
			To(Equal([]string{"plugin-shared"}))
	})
})

var _ = Describe("reconcileResources surfaces a permanently failed instance creation job", func() {
	var env *testingEnvironment
	var namespace string

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)
	})

	// recoveryJob returns a recovery Job for the cluster with the given status,
	// mimicking the bootstrap/recovery Job the operator creates.
	recoveryJob := func(cluster *apiv1.Cluster, status batchv1.JobStatus) batchv1.Job {
		return batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      cluster.Name + "-1-full-recovery",
				Namespace: namespace,
			},
			Status: status,
		}
	}

	It("reports the unrecoverable phase when a job reaches its backoff limit",
		func(ctx SpecContext) {
			recorder := record.NewFakeRecorder(10)
			env.clusterReconciler.Recorder = recorder

			cluster := newFakeCNPGCluster(env.client, namespace)
			failedJob := recoveryJob(cluster, batchv1.JobStatus{
				Failed: 7,
				Conditions: []batchv1.JobCondition{
					{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"},
				},
			})

			resources := &managedResources{jobs: batchv1.JobList{Items: []batchv1.Job{failedJob}}}

			res, err := env.clusterReconciler.reconcileResources(ctx, cluster, resources, postgres.PostgresqlStatusList{})
			Expect(err).ToNot(HaveOccurred())
			Expect(res.RequeueAfter).To(BeNumerically(">", 0))

			var updated apiv1.Cluster
			Expect(env.client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: namespace}, &updated)).
				To(Succeed())
			Expect(updated.Status.Phase).To(Equal(apiv1.PhaseUnrecoverable))
			Expect(updated.Status.PhaseReason).To(ContainSubstring(failedJob.Name))
			event := <-recorder.Events
			Expect(event).To(HavePrefix("Warning InstanceCreationFailed "))
			Expect(event).To(ContainSubstring(failedJob.Name))

			_, err = env.clusterReconciler.reconcileResources(ctx, &updated, resources, postgres.PostgresqlStatusList{})
			Expect(err).ToNot(HaveOccurred())
			select {
			case event := <-recorder.Events:
				Fail("unexpected duplicate event: " + event)
			default:
			}
		})
})

var _ = Describe("mapClusterOwnedResourceToCluster", func() {
	const (
		ns             = "ns"
		referencedName = "referenced-cluster"
	)
	expectedRequest := reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: ns, Name: referencedName},
	}
	clusterRef := corev1.LocalObjectReference{Name: referencedName}

	It("maps a Database to a reconcile request for the referenced cluster", func(ctx SpecContext) {
		db := &apiv1.Database{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "db"},
			Spec:       apiv1.DatabaseSpec{ClusterRef: clusterRef},
		}
		Expect(mapClusterOwnedResourceToCluster(ctx, db)).To(ConsistOf(expectedRequest))
	})

	It("maps a Publication to a reconcile request for the referenced cluster", func(ctx SpecContext) {
		pub := &apiv1.Publication{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "pub"},
			Spec:       apiv1.PublicationSpec{ClusterRef: clusterRef},
		}
		Expect(mapClusterOwnedResourceToCluster(ctx, pub)).To(ConsistOf(expectedRequest))
	})

	It("maps a Subscription to a reconcile request for the referenced cluster", func(ctx SpecContext) {
		sub := &apiv1.Subscription{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "sub"},
			Spec:       apiv1.SubscriptionSpec{ClusterRef: clusterRef},
		}
		Expect(mapClusterOwnedResourceToCluster(ctx, sub)).To(ConsistOf(expectedRequest))
	})

	It("maps a DatabaseRole to a reconcile request for the referenced cluster", func(ctx SpecContext) {
		sub := &apiv1.DatabaseRole{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "sub"},
			Spec:       apiv1.DatabaseRoleSpec{ClusterRef: clusterRef},
		}
		Expect(mapClusterOwnedResourceToCluster(ctx, sub)).To(ConsistOf(expectedRequest))
	})

	It("returns nil when the cluster reference is empty", func(ctx SpecContext) {
		db := &apiv1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "db"}}
		Expect(mapClusterOwnedResourceToCluster(ctx, db)).To(BeNil())
	})

	It("returns nil for an object that does not reference a cluster", func(ctx SpecContext) {
		Expect(mapClusterOwnedResourceToCluster(ctx, &corev1.Secret{})).To(BeNil())
	})
})

var _ = Describe("requireWALArchivingPluginOrDelete", func() {
	var env *testingEnvironment
	var namespace string

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)
	})

	// Creates the Pod of the given instance serial, with its postgres
	// container terminated with the given exit code, and returns its status
	newInstanceStatus := func(
		ctx SpecContext,
		cluster *apiv1.Cluster,
		serial int,
		exitCode int32,
	) postgres.PostgresqlStatus {
		pod, err := specs.NewInstance(ctx, *cluster, serial, true)
		Expect(err).ToNot(HaveOccurred())
		Expect(env.client.Create(ctx, pod)).To(Succeed())

		pod.Status = corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: specs.PostgresContainerName,
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode},
				},
			}},
		}
		return postgres.PostgresqlStatus{Pod: pod}
	}

	podExists := func(ctx SpecContext, name string) bool {
		var pod corev1.Pod
		err := env.client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &pod)
		return err == nil
	}

	It("deletes a replica that quit because the WAL archiving plugin is missing", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace)
		cluster.Status.CurrentPrimary = specs.GetInstanceName(cluster.Name, 1)
		cluster.Status.TargetPrimary = cluster.Status.CurrentPrimary

		primary := newInstanceStatus(ctx, cluster, 1, 0)
		formerPrimary := newInstanceStatus(ctx, cluster, 2, apiv1.MissingWALArchivePlugin)

		res, err := env.clusterReconciler.requireWALArchivingPluginOrDelete(ctx, cluster,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{primary, formerPrimary}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.RequeueAfter).To(Equal(10 * time.Second))
		Expect(podExists(ctx, formerPrimary.Pod.Name)).To(BeFalse())
		Expect(podExists(ctx, primary.Pod.Name)).To(BeTrue())
	})

	It("never deletes the current primary", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace)
		cluster.Status.CurrentPrimary = specs.GetInstanceName(cluster.Name, 1)
		cluster.Status.TargetPrimary = cluster.Status.CurrentPrimary

		primary := newInstanceStatus(ctx, cluster, 1, apiv1.MissingWALArchivePlugin)

		res, err := env.clusterReconciler.requireWALArchivingPluginOrDelete(ctx, cluster,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{primary}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.IsZero()).To(BeTrue())
		Expect(podExists(ctx, primary.Pod.Name)).To(BeTrue())
	})

	It("never deletes the target primary", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace)
		cluster.Status.CurrentPrimary = specs.GetInstanceName(cluster.Name, 1)
		cluster.Status.TargetPrimary = specs.GetInstanceName(cluster.Name, 2)

		target := newInstanceStatus(ctx, cluster, 2, apiv1.MissingWALArchivePlugin)

		res, err := env.clusterReconciler.requireWALArchivingPluginOrDelete(ctx, cluster,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{target}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.IsZero()).To(BeTrue())
		Expect(podExists(ctx, target.Pod.Name)).To(BeTrue())
	})

	It("leaves alone the replicas that quit for another reason", func(ctx SpecContext) {
		cluster := newFakeCNPGCluster(env.client, namespace)
		cluster.Status.CurrentPrimary = specs.GetInstanceName(cluster.Name, 1)
		cluster.Status.TargetPrimary = cluster.Status.CurrentPrimary

		replica := newInstanceStatus(ctx, cluster, 2, apiv1.MissingWALDiskSpaceExitCode)

		res, err := env.clusterReconciler.requireWALArchivingPluginOrDelete(ctx, cluster,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{replica}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.IsZero()).To(BeTrue())
		Expect(podExists(ctx, replica.Pod.Name)).To(BeTrue())
	})
})

var _ = Describe("setDefaults without the webhooks: default storage class", func() {
	const defaultClass = "cnpg-ssd"

	var (
		env       *testingEnvironment
		namespace string
	)

	BeforeEach(func() {
		env = buildTestEnvironment()
		namespace = newFakeNamespace(env.client)

		current := configuration.Current
		config := *current
		config.DefaultStorageClass = defaultClass
		configuration.Current = &config
		DeferCleanup(func() { configuration.Current = current })
	})

	newStoredCluster := func(ctx SpecContext, status apiv1.ClusterStatus) *apiv1.Cluster {
		cluster := &apiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-" + rand.String(10), Namespace: namespace},
			Spec: apiv1.ClusterSpec{
				Instances:            1,
				StorageConfiguration: apiv1.StorageConfiguration{Size: "1Gi"},
				WalStorage:           &apiv1.StorageConfiguration{Size: "1Gi"},
			},
		}
		Expect(env.client.Create(ctx, cluster)).To(Succeed())
		cluster.Status = status
		Expect(env.client.Status().Update(ctx, cluster)).To(Succeed())
		return cluster
	}

	// The admission guard, which runs earlier in the reconciliation, writes
	// the class once it has made sure that the Cluster has no PVC: the
	// reconcile-time defaults, which cannot tell, leave it alone
	DescribeTable("leaves the storage sections as they are",
		func(ctx SpecContext, status apiv1.ClusterStatus) {
			cluster := newStoredCluster(ctx, status)

			Expect(env.clusterReconciler.setDefaults(ctx, cluster)).To(Succeed())

			var stored apiv1.Cluster
			Expect(env.client.Get(ctx, client.ObjectKeyFromObject(cluster), &stored)).To(Succeed())
			Expect(stored.Spec.StorageConfiguration.StorageClass).To(BeNil())
			Expect(stored.Spec.WalStorage.StorageClass).To(BeNil())
			Expect(stored.Spec.Bootstrap.InitDB.Database).To(Equal("app"))
		},
		Entry("of a Cluster that has created no instance", apiv1.ClusterStatus{}),
		Entry("of a Cluster that has created an instance", apiv1.ClusterStatus{TargetPrimary: "cluster-example-1"}),
	)
})

// Until this change, a full WAL disk ended the reconciliation before the PVCs
// were resized: raising the storage size did not free the instance
var _ = Describe("ensureNoFailoverOnFullDisk", func() {
	BeforeEach(func() {
		previous := configuration.Current.AutoGrowEnabled
		configuration.Current.AutoGrowEnabled = true
		DeferCleanup(func() { configuration.Current.AutoGrowEnabled = previous })
	})

	It("still resizes the PVCs while an instance is stopped for lack of WAL space", func(ctx SpecContext) {
		env := buildTestEnvironment()
		namespace := newFakeNamespace(env.client)
		cluster := newFakeCNPGCluster(env.client, namespace)
		pvcs := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)
		cluster.Spec.StorageConfiguration.Size = "2G"

		full := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: cluster.Name + "-1", Namespace: namespace},
			Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name: specs.PostgresContainerName,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: apiv1.MissingWALDiskSpaceExitCode,
				}},
			}}},
		}
		resources := &managedResources{pvcs: corev1.PersistentVolumeClaimList{Items: pvcs}}

		res, err := env.clusterReconciler.ensureNoFailoverOnFullDisk(ctx, cluster, resources,
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{{Pod: full}}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.RequeueAfter).To(BeNumerically(">", 0))
		Expect(cluster.Status.Phase).To(Equal("Not enough disk space"))

		for _, pvc := range pvcs {
			var stored corev1.PersistentVolumeClaim
			Expect(env.client.Get(ctx, types.NamespacedName{Name: pvc.Name, Namespace: namespace}, &stored)).
				To(Succeed())
			Expect(stored.Spec.Resources.Requests.Storage().String()).To(Equal("2G"))
		}
	})

	It("reports the phase even when the PVCs cannot be patched", func(ctx SpecContext) {
		cluster := &apiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-example", Namespace: "default"},
			Spec: apiv1.ClusterSpec{
				Instances: 1, StorageConfiguration: apiv1.StorageConfiguration{Size: "2G"},
			},
		}
		pvc := corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cluster-example-1", Namespace: "default",
				Labels: map[string]string{utils.PvcRoleLabelName: string(utils.PVCRolePgData)},
			},
			Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1G")},
			}},
		}
		full := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-example-1", Namespace: "default"},
			Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name: specs.PostgresContainerName,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: apiv1.MissingWALDiskSpaceExitCode,
				}},
			}}},
		}
		recorder := record.NewFakeRecorder(10)
		r := &ClusterReconciler{
			Recorder: recorder,
			Client: fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
				WithObjects(cluster, &pvc).WithStatusSubresource(cluster).
				WithInterceptorFuncs(interceptor.Funcs{
					Patch: func(ctx context.Context, c client.WithWatch, obj client.Object,
						patch client.Patch, opts ...client.PatchOption,
					) error {
						if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
							return apierrs.NewInvalid(schema.GroupKind{Kind: "PersistentVolumeClaim"}, obj.GetName(), nil)
						}
						return c.Patch(ctx, obj, patch, opts...)
					},
				}).Build(),
		}

		res, err := r.ensureNoFailoverOnFullDisk(ctx, cluster,
			&managedResources{pvcs: corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{pvc}}},
			postgres.PostgresqlStatusList{Items: []postgres.PostgresqlStatus{{Pod: full}}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.RequeueAfter).To(Equal(10 * time.Second))
		Expect(cluster.Status.Phase).To(Equal("Not enough disk space"))
		Expect(recorder.Events).To(Receive(ContainSubstring("ReconciliationFailed")))
		Expect(recorder.Events).ToNot(Receive())
	})

	// The Job creating a replica can run for hours: the volumes of the
	// running instances keep filling meanwhile
	DescribeTable("resizes the PVCs while an instance Job is running, with autoGrow only",
		func(ctx SpecContext, autoGrow *apiv1.AutoGrowConfiguration, resized bool) {
			env := buildTestEnvironment()
			namespace := newFakeNamespace(env.client)
			cluster := newFakeCNPGCluster(env.client, namespace)
			pvcs := generateClusterPVC(env.client, cluster, persistentvolumeclaim.StatusReady)
			previous := pvcs[0].Spec.Resources.Requests.Storage().String()
			cluster.Spec.StorageConfiguration.Size = "2G"
			cluster.Spec.StorageConfiguration.AutoGrow = autoGrow

			resources := &managedResources{
				pvcs: corev1.PersistentVolumeClaimList{Items: pvcs},
				jobs: batchv1.JobList{Items: []batchv1.Job{{
					ObjectMeta: metav1.ObjectMeta{Name: cluster.Name + "-2-join", Namespace: namespace},
					Status:     batchv1.JobStatus{Active: 1},
				}}},
			}

			res, err := env.clusterReconciler.reconcileResources(ctx, cluster, resources, postgres.PostgresqlStatusList{})
			Expect(err).ToNot(HaveOccurred())
			Expect(res.RequeueAfter).To(BeNumerically(">", 0))

			expected := previous
			if resized {
				expected = "2G"
			}
			for _, pvc := range pvcs {
				var stored corev1.PersistentVolumeClaim
				Expect(env.client.Get(ctx, types.NamespacedName{Name: pvc.Name, Namespace: namespace}, &stored)).
					To(Succeed())
				Expect(stored.Spec.Resources.Requests.Storage().String()).To(Equal(expected))
			}
		},
		Entry("with autoGrow", &apiv1.AutoGrowConfiguration{MaxSize: "10G"}, true),
		Entry("without autoGrow, as upstream", nil, false),
	)

	// A failed resize while the Job runs is reported, and the Job is still
	// polled every 5 seconds: an error would put the Cluster under the
	// growing error backoff instead
	It("reports a failed resize while an instance Job is running, keeping the poll", func(ctx SpecContext) {
		cluster := &apiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-example", Namespace: "default"},
			Spec: apiv1.ClusterSpec{StorageConfiguration: apiv1.StorageConfiguration{
				Size: "2G", AutoGrow: &apiv1.AutoGrowConfiguration{MaxSize: "10G"},
			}},
		}
		pvc := corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cluster-example-1", Namespace: "default",
				Labels: map[string]string{utils.PvcRoleLabelName: string(utils.PVCRolePgData)},
			},
			Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1G")},
			}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		recorder := record.NewFakeRecorder(10)
		r := &ClusterReconciler{
			Recorder: recorder,
			Client: fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
				WithObjects(cluster, &pvc).WithStatusSubresource(cluster).
				WithInterceptorFuncs(interceptor.Funcs{
					Patch: func(ctx context.Context, c client.WithWatch, obj client.Object,
						patch client.Patch, opts ...client.PatchOption,
					) error {
						if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
							return apierrs.NewInvalid(schema.GroupKind{Kind: "PersistentVolumeClaim"}, obj.GetName(), nil)
						}
						return c.Patch(ctx, obj, patch, opts...)
					},
				}).Build(),
		}

		res, err := r.reconcileResources(ctx, cluster, &managedResources{
			pvcs: corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{pvc}},
			jobs: batchv1.JobList{Items: []batchv1.Job{{
				ObjectMeta: metav1.ObjectMeta{Name: "cluster-example-2-join", Namespace: "default"},
				Status:     batchv1.JobStatus{Active: 1},
			}}},
		}, postgres.PostgresqlStatusList{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.RequeueAfter).To(Equal(5 * time.Second))
		Expect(recorder.Events).To(Receive(ContainSubstring("ReconciliationFailed")))
	})
})

var _ = Describe("The interval of the storage checks", func() {
	refused := metav1.Condition{
		Type: string(apiv1.ConditionVolumeExpansionRefused), Status: metav1.ConditionTrue,
		Reason: string(apiv1.ConditionReasonExpansionForbidden),
	}
	withAutoGrow := func(cluster *apiv1.Cluster) {
		cluster.Spec.StorageConfiguration = apiv1.StorageConfiguration{
			Size: "1Gi", AutoGrow: &apiv1.AutoGrowConfiguration{},
		}
	}

	It("is zero when no storage check applies", func() {
		Expect(storageRequeueInterval(&apiv1.Cluster{}, nil)).To(BeZero())
	})

	It("retries a refused expansion", func() {
		cluster := &apiv1.Cluster{Status: apiv1.ClusterStatus{Conditions: []metav1.Condition{refused}}}
		Expect(storageRequeueInterval(cluster, nil)).To(Equal(persistentvolumeclaim.VolumeExpansionRetryInterval))
	})

	enableAutoGrow := func(enabled bool) {
		previous := configuration.Current.AutoGrowEnabled
		configuration.Current.AutoGrowEnabled = enabled
		DeferCleanup(func() { configuration.Current.AutoGrowEnabled = previous })
	}

	It("keeps the autoGrow check interval while an expansion is refused", func() {
		enableAutoGrow(true)
		cluster := &apiv1.Cluster{Status: apiv1.ClusterStatus{Conditions: []metav1.Condition{refused}}}
		withAutoGrow(cluster)
		Expect(storageRequeueInterval(cluster, nil)).To(Equal(persistentvolumeclaim.AutoGrowCheckInterval))
	})

	It("ignores autoGrow when the operator does not enable it", func() {
		enableAutoGrow(false)
		cluster := &apiv1.Cluster{}
		withAutoGrow(cluster)
		Expect(storageRequeueInterval(cluster, nil)).To(BeZero())
	})
})
