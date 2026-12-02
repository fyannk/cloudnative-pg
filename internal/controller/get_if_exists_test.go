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

	corev1 "k8s.io/api/core/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	schemeBuilder "github.com/cloudnative-pg/cloudnative-pg/internal/scheme"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("getIfExists", func() {
	key := client.ObjectKey{Namespace: "default", Name: "object"}

	It("reads an object that exists", func(ctx SpecContext) {
		cli := fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
			WithObjects(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
				Data:       map[string][]byte{"key": []byte("value")},
			}).Build()

		var secret corev1.Secret
		found, err := getIfExists(ctx, cli, key, &secret)
		Expect(err).ToNot(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(secret.Data).To(HaveKeyWithValue("key", []byte("value")))
	})

	It("tells that a missing object does not exist, with no error", func(ctx SpecContext) {
		cli := fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).Build()

		found, err := getIfExists(ctx, cli, key, &corev1.Secret{})
		Expect(err).ToNot(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("returns the other errors of the read", func(ctx SpecContext) {
		cli := fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return apierrs.NewForbidden(corev1.Resource("secrets"), key.Name, errors.New("denied"))
				},
			}).Build()

		found, err := getIfExists(ctx, cli, key, &corev1.Secret{})
		Expect(apierrs.IsForbidden(err)).To(BeTrue())
		Expect(found).To(BeFalse())
	})
})
