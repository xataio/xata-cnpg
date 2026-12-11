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

package certs

import "testing"

func TestSameCAPublicKey(t *testing.T) {
	pair, err := CreateRootCA("pg", "default")
	if err != nil {
		t.Fatal(err)
	}
	other, err := CreateRootCA("pg", "default")
	if err != nil {
		t.Fatal(err)
	}
	renewed := *pair
	privateKey, err := renewed.ParseECPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := renewed.RenewCertificate(privateKey, nil, nil); err != nil {
		t.Fatal(err)
	}

	if same, err := SameCAPublicKey(pair.Certificate, renewed.Certificate); err != nil || !same {
		t.Fatalf("renewed certificate: same=%v err=%v", same, err)
	}
	if same, err := SameCAPublicKey(pair.Certificate, other.Certificate); err != nil || same {
		t.Fatalf("other CA: same=%v err=%v", same, err)
	}
	if _, err := SameCAPublicKey([]byte("garbage"), pair.Certificate); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestCheckCAKeySecret(t *testing.T) {
	pair, err := CreateRootCA("pg", "default")
	if err != nil {
		t.Fatal(err)
	}
	other, err := CreateRootCA("pg", "default")
	if err != nil {
		t.Fatal(err)
	}
	caSecret := pair.GenerateCASecret("default", "pg-ca")
	if err := CheckCAKeySecret(caSecret, pair.GenerateCASecret("default", "pg-ca-key")); err != nil {
		t.Fatal(err)
	}
	if err := CheckCAKeySecret(caSecret, other.GenerateCASecret("default", "pg-ca-key")); err == nil {
		t.Fatal("expected an error for another CA")
	}
	delete(caSecret.Data, CACertKey)
	if err := CheckCAKeySecret(caSecret, other.GenerateCASecret("default", "pg-ca-key")); err != nil {
		t.Fatalf("a CA secret without ca.crt must pass: %v", err)
	}
}
