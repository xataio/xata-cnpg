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

package pgbouncer

import (
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
)

func TestPoolerRoleOmitsCAKeySecret(t *testing.T) {
	pooler := &apiv1.Pooler{
		ObjectMeta: metav1.ObjectMeta{Name: "pooler", Namespace: "default"},
		Spec:       apiv1.PoolerSpec{Cluster: apiv1.LocalObjectReference{Name: "pg"}},
		Status: apiv1.PoolerStatus{
			Secrets: &apiv1.PoolerSecrets{
				ServerCA: apiv1.SecretVersion{Name: "pg-ca-key"},
				ClientCA: apiv1.SecretVersion{Name: "pg-ca"},
			},
		},
	}

	role := Role(pooler)
	var found bool
	for _, rule := range role.Rules {
		if slices.Contains(rule.ResourceNames, "pg-ca-key") {
			t.Fatalf("pooler role includes pg-ca-key: %+v", rule)
		}
		found = found || slices.Contains(rule.ResourceNames, "pg-ca")
	}
	if !found {
		t.Fatal("pooler role misses pg-ca")
	}
}
