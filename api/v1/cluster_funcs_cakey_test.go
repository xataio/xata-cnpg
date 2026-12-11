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

package v1

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCAKeySecretName(t *testing.T) {
	cluster := &Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg"}}
	if got := cluster.GetCAKeySecretName(); got != "pg-ca-key" {
		t.Fatalf("unexpected name %q", got)
	}
	if !cluster.UsesSecret("pg-ca-key") {
		t.Fatal("UsesSecret does not include the CA key secret")
	}
	if cluster.UsesSecret("other-ca-key") {
		t.Fatal("UsesSecret includes another cluster's CA key secret")
	}
}

func TestCanUseCAKeySecret(t *testing.T) {
	cluster := &Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg"}}
	if !cluster.CanUseCAKeySecret() {
		t.Fatal("operator-managed CA must allow the key secret")
	}
	cluster.Spec.Certificates = &CertificatesConfiguration{ServerCASecret: "user-ca"}
	if !cluster.CanUseCAKeySecret() {
		t.Fatal("a user CA with another name must allow the key secret")
	}
	cluster.Spec.Certificates = &CertificatesConfiguration{ServerCASecret: "pg-ca"}
	if cluster.CanUseCAKeySecret() {
		t.Fatal("a user server CA named pg-ca must prevent the key secret")
	}
	cluster.Spec.Certificates = &CertificatesConfiguration{ClientCASecret: "pg-ca"}
	if cluster.CanUseCAKeySecret() {
		t.Fatal("a user client CA named pg-ca must prevent the key secret")
	}
}
