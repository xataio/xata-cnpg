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

package certificate

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	schemeBuilder "github.com/xataio/xata-cnpg/internal/scheme"
	"github.com/xataio/xata-cnpg/pkg/certs"
)

func TestGetClientCASecret(t *testing.T) {
	ctx := context.Background()
	pair, err := certs.CreateRootCA("pg", "default")
	if err != nil {
		t.Fatal(err)
	}
	cluster := &apiv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "default"}}
	legacy := pair.GenerateCASecret("default", "pg-ca")
	keySecret := pair.GenerateCASecret("default", "pg-ca-key")
	userCA := pair.GenerateCASecret("default", "user-ca")

	newClient := func(objects ...client.Object) client.Client {
		return fake.NewClientBuilder().WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
			WithObjects(objects...).Build()
	}

	got, err := getClientCASecret(ctx, newClient(legacy), cluster)
	if err != nil || got.Name != "pg-ca" {
		t.Fatalf("expected legacy fallback, got %v, %v", got, err)
	}

	got, err = getClientCASecret(ctx, newClient(legacy, keySecret), cluster)
	if err != nil || got.Name != "pg-ca-key" {
		t.Fatalf("expected the key secret, got %v, %v", got, err)
	}

	other, err := certs.CreateRootCA("other", "default")
	if err != nil {
		t.Fatal(err)
	}
	foreign := other.GenerateCASecret("default", "pg-ca-key")
	if _, err := getClientCASecret(ctx, newClient(legacy, foreign), cluster); err == nil {
		t.Fatal("expected an error for a key secret of another CA")
	}

	mixedCluster := cluster.DeepCopy()
	mixedCluster.Spec.Certificates = &apiv1.CertificatesConfiguration{ServerCASecret: "pg-ca"}
	got, err = getClientCASecret(ctx, newClient(legacy, keySecret), mixedCluster)
	if err != nil || got.Name != "pg-ca" {
		t.Fatalf("expected pg-ca in mixed mode, got %v, %v", got, err)
	}

	userCluster := cluster.DeepCopy()
	userCluster.Spec.Certificates = &apiv1.CertificatesConfiguration{ClientCASecret: "user-ca"}
	got, err = getClientCASecret(ctx, newClient(userCA, legacy, keySecret), userCluster)
	if err != nil || got.Name != "user-ca" {
		t.Fatalf("expected the user-provided CA, got %v, %v", got, err)
	}
}
