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

package report

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/cloudnative-pg/cloudnative-pg/internal/cmd/plugin"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// An OLM object may carry the labels of the fork and of the upstream
// package: it is listed once
var _ = Describe("The OLM objects of the report", func() {
	subscription := func(name string, labels map[string]string) *unstructured.Unstructured {
		object := &unstructured.Unstructured{}
		object.SetAPIVersion("operators.coreos.com/v1alpha1")
		object.SetKind("Subscription")
		object.SetNamespace(operatorsNamespace)
		object.SetName(name)
		object.SetUID(k8stypes.UID("uid-" + name))
		object.SetLabels(labels)
		return object
	}

	It("lists an object carrying the labels of both packages once", func(ctx SpecContext) {
		savedNamespace := plugin.Namespace
		plugin.Namespace = operatorsNamespace
		DeferCleanup(func() { plugin.Namespace = savedNamespace })
		labels := getLabelsOperatorsNamespace()

		cli := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{
				{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "subscriptions"}: "SubscriptionList",
			},
			subscription("both", map[string]string{labels[0]: "", labels[1]: ""}),
			subscription("fork", map[string]string{labels[0]: ""}),
			subscription("upstream", map[string]string{labels[1]: ""}),
			subscription("other", map[string]string{"unrelated": ""}),
		)

		list, err := getOlmResourceList(ctx, cli, operatorsNamespace, "subscriptions")
		Expect(err).ToNot(HaveOccurred())
		items := list.(*unstructured.UnstructuredList).Items
		names := make([]string, 0, len(items))
		for _, item := range items {
			names = append(names, item.GetName())
		}
		Expect(names).To(ConsistOf("both", "fork", "upstream"))
	})
})
