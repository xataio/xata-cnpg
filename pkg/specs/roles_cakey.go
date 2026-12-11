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

package specs

import (
	"slices"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
)

// WithoutCAKeySecret removes the operator-only CA key secret of the given
// cluster from a list of secret names
func WithoutCAKeySecret(secretNames []string, clusterName string) []string {
	keySecretName := clusterName + apiv1.CAKeySecretSuffix
	return slices.DeleteFunc(secretNames, func(name string) bool {
		return name == keySecretName
	})
}
