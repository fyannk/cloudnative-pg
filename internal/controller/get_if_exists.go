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

	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// getIfExists reads the object of the key into obj and tells whether it
// exists. A NotFound is no error: the object is missing.
//
// It is read before being created because, under a ResourceQuota, the API
// server checks the quota before checking whether the object exists:
// creating an object that already exists consumes quota until the next
// recount, and is rejected when the quota is full. The objects that every
// reconciliation ensures are therefore created only when missing.
func getIfExists(ctx context.Context, c client.Reader, key client.ObjectKey, obj client.Object) (bool, error) {
	err := c.Get(ctx, key, obj)
	switch {
	case err == nil:
		return true, nil
	case apierrs.IsNotFound(err):
		return false, nil
	default:
		return false, err
	}
}
