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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/certs"
)

// getClientCASecret returns the secret holding the key pair of the client
// CA, preferring <cluster>-ca-key for an operator-managed CA
func getClientCASecret(ctx context.Context, cli client.Client, cluster *apiv1.Cluster) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := cli.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: cluster.GetClientCASecretName()}, &secret)
	if err != nil {
		return nil, err
	}
	if (cluster.Spec.Certificates != nil && cluster.Spec.Certificates.ClientCASecret != "") ||
		!cluster.CanUseCAKeySecret() {
		return &secret, nil
	}

	var keySecret corev1.Secret
	err = cli.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: cluster.GetCAKeySecretName()}, &keySecret)
	if apierrors.IsNotFound(err) {
		return &secret, nil
	}
	if err != nil {
		return nil, err
	}
	if err := certs.CheckCAKeySecret(&secret, &keySecret); err != nil {
		return nil, err
	}
	return &keySecret, nil
}
