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
	"errors"
	"reflect"
	"time"

	volumesnapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	corev1 "k8s.io/api/core/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	schemeBuilder "github.com/cloudnative-pg/cloudnative-pg/internal/scheme"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// NODE_STATUS_UNAVAILABLE_POLICY: an unknown value stops the start when the
// configuration is loaded, fail stops it once the Node API is found missing
var _ = Describe("The policy when no node state is read", func() {
	It("refuses an unknown policy", func() {
		conf := configuration.NewConfiguration()
		conf.NodeStatusUnavailablePolicy = "ignore"
		Expect(conf.ValidateNodeStatusUnavailablePolicy()).To(MatchError(ContainSubstring("NODE_STATUS_UNAVAILABLE_POLICY")))
	})

	It("refuses to start with fail when the Node API is not accessible", func(ctx SpecContext) {
		// the startup probe finds the Nodes forbidden
		cli := fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
					if _, ok := list.(*corev1.NodeList); ok {
						return apierrs.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", errors.New("denied"))
					}
					return nil
				},
			}).Build()
		conf := configuration.NewConfiguration()
		conf.NodeStatusUnavailablePolicy = configuration.NodeStatusUnavailablePolicyFail
		Expect(probeOptionalAPIs(ctx, cli, conf)).To(Succeed())
		Expect(conf.APINodeEnabled).To(BeFalse())
		Expect(resolveNodeStatusSource(conf)).To(MatchError(ContainSubstring("NODE_STATUS_UNAVAILABLE_POLICY=fail")))
	})

	It("starts with fail when API_NODE_ENABLED=false disables the Node API", func() {
		conf := configuration.NewConfiguration()
		conf.APINodeEnabled = false
		conf.NodeStatusUnavailablePolicy = configuration.NodeStatusUnavailablePolicyFail
		Expect(resolveNodeStatusSource(conf)).To(Succeed())
		Expect(conf.ReadsNoNodeStatus()).To(BeTrue())
	})

	It("runs in degraded mode with the default policy", func() {
		conf := configuration.NewConfiguration()
		conf.APINodeEnabled = false
		Expect(resolveNodeStatusSource(conf)).To(Succeed())
		Expect(conf.ReadsNoNodeStatus()).To(BeTrue())
	})
})

// The operator probes the optional APIs once: what the probe finds holds for
// the life of the process
var _ = Describe("the startup probe of the optional APIs", func() {
	type api struct {
		list    client.ObjectList
		enabled func(conf *configuration.Data) *bool
	}
	apis := map[string]api{
		"PodMonitor": {
			&monitoringv1.PodMonitorList{},
			func(conf *configuration.Data) *bool { return &conf.APIPodMonitorEnabled },
		},
		"VolumeSnapshot": {
			&volumesnapshotv1.VolumeSnapshotList{},
			func(conf *configuration.Data) *bool { return &conf.APIVolumeSnapshotEnabled },
		},
		"ClusterImageCatalog": {
			&apiv1.ClusterImageCatalogList{},
			func(conf *configuration.Data) *bool { return &conf.APIClusterImageCatalogEnabled },
		},
		"Node": {
			&corev1.NodeList{},
			func(conf *configuration.Data) *bool { return &conf.APINodeEnabled },
		},
	}
	resource := schema.GroupResource{Resource: "things"}

	for name, target := range apis {
		DescribeTable(name,
			func(ctx SpecContext, listErr error, configured, enabled, failed bool) {
				listed := false
				cli := fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
					WithInterceptorFuncs(interceptor.Funcs{
						List: func(_ context.Context, _ client.WithWatch, list client.ObjectList,
							_ ...client.ListOption,
						) error {
							if reflect.TypeOf(list) != reflect.TypeOf(target.list) {
								return nil
							}
							listed = true
							return listErr
						},
					}).Build()
				conf := &configuration.Data{
					APIPodMonitorEnabled: true, APIVolumeSnapshotEnabled: true,
					APIClusterImageCatalogEnabled: true, APINodeEnabled: true,
				}
				*target.enabled(conf) = configured

				err := probeOptionalAPIs(ctx, cli, conf)
				Expect(err != nil).To(Equal(failed))
				Expect(listed).To(Equal(configured))
				if !failed {
					Expect(*target.enabled(conf)).To(Equal(enabled))
				}
				for other, otherAPI := range apis {
					if other != name {
						Expect(*otherAPI.enabled(conf)).To(BeTrue(), other)
					}
				}
			},
			Entry("available", nil, true, true, false),
			Entry("forbidden", apierrs.NewForbidden(resource, "", nil), true, false, false),
			Entry("not installed", &meta.NoKindMatchError{}, true, false, false),
			Entry("failing for another reason", errors.New("timeout"), true, false, true),
			Entry("disabled by its setting", nil, false, false, false),
		)
	}

	// An API server that never answers a probe must stop the start of the
	// operator, which then restarts, rather than hang it
	It("stops the start when a probe does not answer in time", func(ctx SpecContext) {
		previous := optionalAPIProbeTimeout
		optionalAPIProbeTimeout = 50 * time.Millisecond
		DeferCleanup(func() { optionalAPIProbeTimeout = previous })

		cli := fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(ctx context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
					<-ctx.Done()
					return ctx.Err()
				},
			}).Build()
		conf := configuration.NewConfiguration()

		start := time.Now()
		Expect(probeOptionalAPIs(ctx, cli, conf)).To(MatchError(context.DeadlineExceeded))
		Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
	})
})
