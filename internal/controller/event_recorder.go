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
	"sync"
)

// stateTracker remembers the last state seen of an object, for the events to
// be recorded when the state begins and not at each reconciliation
type stateTracker struct {
	states sync.Map
}

// begins tells whether the state differs from the previous one of the key.
// An empty state forgets the key.
func (t *stateTracker) begins(key, state string) bool {
	if state == "" {
		t.states.Delete(key)
		return false
	}
	previous, loaded := t.states.Swap(key, state)
	return !loaded || previous != state
}
