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
	"bytes"
	"context"
	"fmt"

	"github.com/cloudnative-pg/machinery/pkg/log"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/internal/configuration"
	"github.com/xataio/xata-cnpg/pkg/certs"
	"github.com/xataio/xata-cnpg/pkg/utils"
)

// ensureOperatorCASecret ensures the operator-managed CA exists and returns
// the secret holding its key pair: <cluster>-ca-key when present, otherwise
// the legacy <cluster>-ca.
func (r *ClusterReconciler) ensureOperatorCASecret(
	ctx context.Context,
	cluster *apiv1.Cluster,
	caSecretName string,
) (*corev1.Secret, error) {
	keySecretName := cluster.GetCAKeySecretName()
	if certificates := cluster.Spec.Certificates; certificates != nil &&
		(certificates.ServerCASecret == keySecretName || certificates.ClientCASecret == keySecretName) {
		return nil, fmt.Errorf("secret name %s is reserved for the operator-managed CA", keySecretName)
	}
	if !cluster.CanUseCAKeySecret() {
		return r.ensureCASecret(ctx, cluster, caSecretName)
	}

	keySecret, caSecret, err := getOperatorCASecrets(ctx, r.Client, cluster, caSecretName)
	if err == nil && keySecret == nil && caSecret == nil {
		// Never mint a CA on a stale cache
		keySecret, caSecret, err = getOperatorCASecrets(ctx, r.liveReader(), cluster, caSecretName)
	}
	if err != nil {
		return nil, err
	}

	separate := configuration.Current.SeparateCAKey
	switch {
	case keySecret != nil:
	case caSecret == nil && !separate:
		return r.ensureCASecret(ctx, cluster, caSecretName)
	case caSecret == nil:
		pair, err := certs.CreateRootCA(cluster.Name, cluster.Namespace)
		if err != nil {
			return nil, fmt.Errorf("while creating the CA of the cluster: %w", err)
		}
		if keySecret, err = r.createCAKeySecret(ctx, cluster, pair); err != nil {
			return nil, err
		}
	case len(caSecret.Data[certs.CAPrivateKeyKey]) == 0:
		return nil, fmt.Errorf("CA secret %s has no %s and secret %s does not exist",
			caSecretName, certs.CAPrivateKeyKey, keySecretName)
	case !separate:
		if err := r.renewCASecret(ctx, caSecret); err != nil {
			return nil, err
		}
		return caSecret, nil
	default:
		pair, err := certs.ParseCASecret(caSecret)
		if err != nil {
			return nil, fmt.Errorf("while parsing CA secret %s: %w", caSecretName, err)
		}
		log.FromContext(ctx).Info("Moving the CA key pair to its own secret",
			"from", caSecretName, "to", keySecretName)
		if keySecret, err = r.createCAKeySecret(ctx, cluster, pair); err != nil {
			return nil, err
		}
	}

	if caSecret != nil {
		if err := certs.CheckCAKeySecret(caSecret, keySecret); err != nil {
			return nil, err
		}
	}
	if err := r.renewCASecret(ctx, keySecret); err != nil {
		return nil, err
	}
	if err := r.syncPublicCASecret(ctx, cluster, caSecretName, caSecret, keySecret); err != nil {
		return nil, err
	}
	return keySecret, nil
}

// getOperatorCASecrets returns the CA key secret and the CA secret, nil
// when not found
func getOperatorCASecrets(
	ctx context.Context,
	reader client.Reader,
	cluster *apiv1.Cluster,
	caSecretName string,
) (keySecret, caSecret *corev1.Secret, err error) {
	if keySecret, err = readSecretOrNil(ctx, reader, cluster.Namespace, cluster.GetCAKeySecretName()); err != nil {
		return nil, nil, err
	}
	if caSecret, err = readSecretOrNil(ctx, reader, cluster.Namespace, caSecretName); err != nil {
		return nil, nil, err
	}
	return keySecret, caSecret, nil
}

func readSecretOrNil(ctx context.Context, reader client.Reader, namespace, name string) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &secret)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &secret, nil
}

// createCAKeySecret creates <cluster>-ca-key. If it already exists, the
// existing one is returned.
func (r *ClusterReconciler) createCAKeySecret(
	ctx context.Context,
	cluster *apiv1.Cluster,
	pair *certs.KeyPair,
) (*corev1.Secret, error) {
	keySecret := pair.GenerateCASecret(cluster.Namespace, cluster.GetCAKeySecretName())
	utils.SetAsOwnedBy(&keySecret.ObjectMeta, cluster.ObjectMeta, cluster.TypeMeta)
	err := r.Create(ctx, keySecret)
	if apierrors.IsAlreadyExists(err) {
		var existing corev1.Secret
		err = r.liveReader().Get(ctx, client.ObjectKeyFromObject(keySecret), &existing)
		return &existing, err
	}
	if err != nil {
		return nil, err
	}
	return keySecret, nil
}

// syncPublicCASecret makes the CA secret hold only the ca.crt of the
// key secret
func (r *ClusterReconciler) syncPublicCASecret(
	ctx context.Context,
	cluster *apiv1.Cluster,
	caSecretName string,
	caSecret *corev1.Secret,
	keySecret *corev1.Secret,
) error {
	caCert := keySecret.Data[certs.CACertKey]
	if caSecret != nil && isPublicCASecretSynced(caSecret, caCert) {
		return nil
	}

	// Re-read to avoid conflicts on a stale cache
	caSecret, err := readSecretOrNil(ctx, r.liveReader(), cluster.Namespace, caSecretName)
	if err != nil {
		return err
	}
	if caSecret == nil {
		caSecret = &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      caSecretName,
				Namespace: cluster.Namespace,
				Labels: map[string]string{
					utils.KubernetesAppManagedByLabelName: utils.ManagerName,
				},
			},
			Data: map[string][]byte{certs.CACertKey: caCert},
			Type: corev1.SecretTypeOpaque,
		}
		utils.SetAsOwnedBy(&caSecret.ObjectMeta, cluster.ObjectMeta, cluster.TypeMeta)
		return r.Create(ctx, caSecret)
	}
	if err := certs.CheckCAKeySecret(caSecret, keySecret); err != nil {
		return err
	}
	if isPublicCASecretSynced(caSecret, caCert) {
		return nil
	}

	origSecret := caSecret.DeepCopy()
	if caSecret.Data == nil {
		caSecret.Data = map[string][]byte{}
	}
	delete(caSecret.Data, certs.CAPrivateKeyKey)
	caSecret.Data[certs.CACertKey] = caCert
	return r.Patch(ctx, caSecret, client.MergeFromWithOptions(origSecret, client.MergeFromWithOptimisticLock{}))
}

func isPublicCASecretSynced(caSecret *corev1.Secret, caCert []byte) bool {
	_, hasKey := caSecret.Data[certs.CAPrivateKeyKey]
	return !hasKey && bytes.Equal(caSecret.Data[certs.CACertKey], caCert)
}

// getClientCASigningSecret returns the secret holding the key pair of the
// client CA
func (r *ClusterReconciler) getClientCASigningSecret(
	ctx context.Context,
	cluster *apiv1.Cluster,
) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: cluster.GetClientCASecretName()}, &secret)
	if err != nil {
		return nil, err
	}

	if (cluster.Spec.Certificates == nil || cluster.Spec.Certificates.ClientCASecret == "") &&
		cluster.CanUseCAKeySecret() {
		keySecret, err := readSecretOrNil(ctx, r.Client, cluster.Namespace, cluster.GetCAKeySecretName())
		if err != nil {
			return nil, err
		}
		if keySecret != nil {
			if err := certs.CheckCAKeySecret(&secret, keySecret); err != nil {
				return nil, err
			}
			return keySecret, nil
		}
	}
	return &secret, nil
}

func (r *ClusterReconciler) liveReader() client.Reader {
	if r.apiReader != nil {
		return r.apiReader
	}
	return r.Client
}
