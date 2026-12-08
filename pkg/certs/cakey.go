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

import (
	"crypto"
	"fmt"

	corev1 "k8s.io/api/core/v1"
)

// SameCAPublicKey checks whether two PEM certificates share the public key
func SameCAPublicKey(first, second []byte) (bool, error) {
	firstCert, err := KeyPair{Certificate: first}.ParseCertificate()
	if err != nil {
		return false, err
	}
	secondCert, err := KeyPair{Certificate: second}.ParseCertificate()
	if err != nil {
		return false, err
	}
	key, ok := firstCert.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok {
		return false, fmt.Errorf("unsupported public key type %T", firstCert.PublicKey)
	}
	return key.Equal(secondCert.PublicKey), nil
}

// CheckCAKeySecret checks that the CA key secret belongs to the CA whose
// certificate is in the CA secret. A CA secret without ca.crt passes.
func CheckCAKeySecret(caSecret, keySecret *corev1.Secret) error {
	caCert := caSecret.Data[CACertKey]
	if len(caCert) == 0 {
		return nil
	}
	same, err := SameCAPublicKey(caCert, keySecret.Data[CACertKey])
	if err != nil {
		return fmt.Errorf("comparing secrets %s and %s: %w", caSecret.Name, keySecret.Name, err)
	}
	if !same {
		return fmt.Errorf("secret %s does not belong to the CA in secret %s", keySecret.Name, caSecret.Name)
	}
	return nil
}
