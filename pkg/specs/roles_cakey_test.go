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
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
)

func TestInstanceRoleOmitsCAKeySecret(t *testing.T) {
	cluster := apiv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "default"},
		Spec: apiv1.ClusterSpec{
			Certificates: &apiv1.CertificatesConfiguration{
				ServerCASecret: "pg-ca-key",
				ClientCASecret: "pg-ca-key",
			},
			Monitoring: &apiv1.MonitoringConfiguration{
				CustomQueriesSecret: []apiv1.SecretKeySelector{
					{LocalObjectReference: apiv1.LocalObjectReference{Name: "pg-ca-key"}, Key: "queries"},
				},
			},
		},
	}

	names := getInvolvedSecretNames(cluster, nil)
	if slices.Contains(names, cluster.GetCAKeySecretName()) {
		t.Fatalf("instance role includes %s: %v", cluster.GetCAKeySecretName(), names)
	}

	role := CreateRole(cluster, nil, nil)
	for _, rule := range role.Rules {
		if slices.Contains(rule.ResourceNames, cluster.GetCAKeySecretName()) {
			t.Fatalf("role rule includes %s: %+v", cluster.GetCAKeySecretName(), rule)
		}
	}
}

func TestInstanceRoleKeepsCASecret(t *testing.T) {
	cluster := apiv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "default"}}
	names := getInvolvedSecretNames(cluster, nil)
	if !slices.Contains(names, "pg-ca") {
		t.Fatalf("instance role misses pg-ca: %v", names)
	}
}

func TestWithoutCAKeySecret(t *testing.T) {
	got := WithoutCAKeySecret([]string{"pg-ca", "pg-ca-key", "other-ca-key"}, "pg")
	if !slices.Equal(got, []string{"pg-ca", "other-ca-key"}) {
		t.Fatalf("unexpected result %v", got)
	}
}
