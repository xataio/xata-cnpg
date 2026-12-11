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
	"crypto/x509"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/internal/configuration"
	schemeBuilder "github.com/xataio/xata-cnpg/internal/scheme"
	"github.com/xataio/xata-cnpg/pkg/certs"
)

const caKeyTestNamespace = "default"

func setSeparateCAKey(t *testing.T, value bool) {
	t.Helper()
	old := configuration.Current.SeparateCAKey
	configuration.Current.SeparateCAKey = value
	t.Cleanup(func() { configuration.Current.SeparateCAKey = old })
}

func newCAKeyTestCluster() *apiv1.Cluster {
	cluster := &apiv1.Cluster{
		TypeMeta: metav1.TypeMeta{
			APIVersion: apiv1.SchemeGroupVersion.String(),
			Kind:       apiv1.ClusterKind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pg",
			Namespace: caKeyTestNamespace,
			UID:       "cluster-uid",
		},
	}
	cluster.SetDefaults()
	return cluster
}

func newCAKeyTestReconciler(objects ...client.Object) (*ClusterReconciler, client.Client) {
	cli := fake.NewClientBuilder().
		WithScheme(schemeBuilder.BuildWithAllKnownScheme()).
		WithObjects(objects...).
		Build()
	return &ClusterReconciler{
		Client:    cli,
		apiReader: cli,
		Recorder:  record.NewFakeRecorder(100),
	}, cli
}

func newLegacyCASecret(t *testing.T, cluster *apiv1.Cluster) (*corev1.Secret, *certs.KeyPair) {
	t.Helper()
	pair, err := certs.CreateRootCA(cluster.Name, cluster.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	return pair.GenerateCASecret(cluster.Namespace, cluster.GetServerCASecretName()), pair
}

func getTestSecret(t *testing.T, cli client.Client, name string) *corev1.Secret {
	t.Helper()
	var secret corev1.Secret
	if err := cli.Get(context.Background(),
		client.ObjectKey{Namespace: caKeyTestNamespace, Name: name}, &secret); err != nil {
		t.Fatalf("getting secret %s: %v", name, err)
	}
	return &secret
}

func assertSecretMissing(t *testing.T, cli client.Client, name string) {
	t.Helper()
	var secret corev1.Secret
	err := cli.Get(context.Background(), client.ObjectKey{Namespace: caKeyTestNamespace, Name: name}, &secret)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected secret %s to be missing, got err=%v", name, err)
	}
}

// assertSplit checks the split layout and returns the key secret
func assertSplit(t *testing.T, cli client.Client, cluster *apiv1.Cluster) *corev1.Secret {
	t.Helper()
	keySecret := getTestSecret(t, cli, cluster.GetCAKeySecretName())
	if _, err := certs.ParseCASecret(keySecret); err != nil {
		t.Fatalf("key secret is not a valid CA secret: %v", err)
	}
	caSecret := getTestSecret(t, cli, cluster.GetServerCASecretName())
	if _, ok := caSecret.Data[certs.CAPrivateKeyKey]; ok {
		t.Fatalf("%s still holds %s", caSecret.Name, certs.CAPrivateKeyKey)
	}
	if !bytes.Equal(caSecret.Data[certs.CACertKey], keySecret.Data[certs.CACertKey]) {
		t.Fatalf("%s ca.crt differs from the key secret", caSecret.Name)
	}
	return keySecret
}

func assertOwnedByCluster(t *testing.T, secret *corev1.Secret, cluster *apiv1.Cluster) {
	t.Helper()
	refs := secret.GetOwnerReferences()
	if len(refs) != 1 || refs[0].UID != cluster.UID || refs[0].Controller == nil || !*refs[0].Controller {
		t.Fatalf("secret %s is not controlled by the cluster: %+v", secret.Name, refs)
	}
}

func assertLeafVerifies(t *testing.T, cli client.Client, caCert []byte, name string, usage x509.ExtKeyUsage) {
	t.Helper()
	leaf, err := certs.ParseServerSecret(getTestSecret(t, cli, name))
	if err != nil {
		t.Fatal(err)
	}
	opts := &x509.VerifyOptions{KeyUsages: []x509.ExtKeyUsage{usage}}
	if err := leaf.IsValid(&certs.KeyPair{Certificate: caCert}, opts); err != nil {
		t.Fatalf("%s does not verify against ca.crt: %v", name, err)
	}
}

func TestCAKeyFreshClusterFlagOff(t *testing.T) {
	setSeparateCAKey(t, false)
	cluster := newCAKeyTestCluster()
	r, cli := newCAKeyTestReconciler(cluster)

	if err := r.setupPostgresPKI(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}

	caSecret := getTestSecret(t, cli, cluster.GetServerCASecretName())
	if _, err := certs.ParseCASecret(caSecret); err != nil {
		t.Fatalf("expected legacy CA secret with key pair: %v", err)
	}
	assertSecretMissing(t, cli, cluster.GetCAKeySecretName())
}

func TestCAKeyFreshClusterFlagOn(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	r, cli := newCAKeyTestReconciler(cluster)
	ctx := context.Background()

	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}

	keySecret := assertSplit(t, cli, cluster)
	assertOwnedByCluster(t, keySecret, cluster)
	caSecret := getTestSecret(t, cli, cluster.GetServerCASecretName())
	assertOwnedByCluster(t, caSecret, cluster)

	caCert := caSecret.Data[certs.CACertKey]
	assertLeafVerifies(t, cli, caCert, cluster.GetServerTLSSecretName(), x509.ExtKeyUsageServerAuth)
	assertLeafVerifies(t, cli, caCert, cluster.GetReplicationSecretName(), x509.ExtKeyUsageClientAuth)

	// A second pass is a no-op
	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	again := assertSplit(t, cli, cluster)
	if again.ResourceVersion != keySecret.ResourceVersion {
		t.Fatal("key secret changed on the second pass")
	}
}

func TestCAKeyMigrateLegacy(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	legacy, pair := newLegacyCASecret(t, cluster)
	r, cli := newCAKeyTestReconciler(cluster, legacy)

	signing, err := r.ensureOperatorCASecret(context.Background(), cluster, cluster.GetServerCASecretName())
	if err != nil {
		t.Fatal(err)
	}
	if signing.Name != cluster.GetCAKeySecretName() {
		t.Fatalf("expected the key secret to be returned, got %s", signing.Name)
	}

	keySecret := assertSplit(t, cli, cluster)
	assertOwnedByCluster(t, keySecret, cluster)
	if !bytes.Equal(keySecret.Data[certs.CAPrivateKeyKey], pair.Private) ||
		!bytes.Equal(keySecret.Data[certs.CACertKey], pair.Certificate) {
		t.Fatal("migration changed the CA key pair")
	}
}

func TestCAKeyInterruptedMigration(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	legacy, pair := newLegacyCASecret(t, cluster)
	keySecret := pair.GenerateCASecret(cluster.Namespace, cluster.GetCAKeySecretName())
	r, cli := newCAKeyTestReconciler(cluster, legacy, keySecret)

	if _, err := r.ensureOperatorCASecret(context.Background(), cluster, cluster.GetServerCASecretName()); err != nil {
		t.Fatal(err)
	}
	got := assertSplit(t, cli, cluster)
	if !bytes.Equal(got.Data[certs.CAPrivateKeyKey], pair.Private) {
		t.Fatal("key secret changed")
	}
}

func TestCAKeyForeignKeySecretRejected(t *testing.T) {
	for _, separate := range []bool{false, true} {
		setSeparateCAKey(t, separate)
		cluster := newCAKeyTestCluster()
		legacy, pair := newLegacyCASecret(t, cluster)
		other, err := certs.CreateRootCA("other", cluster.Namespace)
		if err != nil {
			t.Fatal(err)
		}
		foreign := other.GenerateCASecret(cluster.Namespace, cluster.GetCAKeySecretName())
		r, cli := newCAKeyTestReconciler(cluster, legacy, foreign)
		caBefore := getTestSecret(t, cli, cluster.GetServerCASecretName())
		keyBefore := getTestSecret(t, cli, cluster.GetCAKeySecretName())

		if err := r.setupPostgresPKI(context.Background(), cluster); err == nil {
			t.Fatalf("separate=%v: expected an error", separate)
		}
		if _, err := r.getClientCASigningSecret(context.Background(), cluster); err == nil {
			t.Fatalf("separate=%v: expected an error for the pooler signing secret", separate)
		}

		caAfter := getTestSecret(t, cli, cluster.GetServerCASecretName())
		keyAfter := getTestSecret(t, cli, cluster.GetCAKeySecretName())
		if caAfter.ResourceVersion != caBefore.ResourceVersion || keyAfter.ResourceVersion != keyBefore.ResourceVersion {
			t.Fatalf("separate=%v: secrets changed", separate)
		}
		if !bytes.Equal(caAfter.Data[certs.CAPrivateKeyKey], pair.Private) {
			t.Fatalf("separate=%v: ca.key was removed", separate)
		}
		assertSecretMissing(t, cli, cluster.GetServerTLSSecretName())
	}
}

func TestCAKeyInterruptedRenewalSyncs(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	r, cli := newCAKeyTestReconciler(cluster)
	ctx := context.Background()
	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}

	// Renew the key secret only, as if the operator stopped before the sync
	keySecret := assertSplit(t, cli, cluster)
	pair, err := certs.ParseCASecret(keySecret)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := pair.ParseECPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := pair.RenewCertificate(privateKey, nil, nil); err != nil {
		t.Fatal(err)
	}
	keySecret.Data[certs.CACertKey] = pair.Certificate
	if err := cli.Update(ctx, keySecret); err != nil {
		t.Fatal(err)
	}

	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	got := getTestSecret(t, cli, cluster.GetServerCASecretName())
	if !bytes.Equal(got.Data[certs.CACertKey], pair.Certificate) {
		t.Fatal("renewed ca.crt was not propagated")
	}
}

func TestCAKeyRecreatePublicSecret(t *testing.T) {
	setSeparateCAKey(t, false)
	cluster := newCAKeyTestCluster()
	_, pair := newLegacyCASecret(t, cluster)
	keySecret := pair.GenerateCASecret(cluster.Namespace, cluster.GetCAKeySecretName())
	r, cli := newCAKeyTestReconciler(cluster, keySecret)

	if err := r.setupPostgresPKI(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}
	got := assertSplit(t, cli, cluster)
	if !bytes.Equal(got.Data[certs.CAPrivateKeyKey], pair.Private) {
		t.Fatal("key secret changed")
	}
}

func TestCAKeyTolerantReadFlagOff(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	r, cli := newCAKeyTestReconciler(cluster)
	ctx := context.Background()
	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	before := assertSplit(t, cli, cluster)

	setSeparateCAKey(t, false)
	signing, err := r.ensureOperatorCASecret(ctx, cluster, cluster.GetServerCASecretName())
	if err != nil {
		t.Fatal(err)
	}
	if signing.Name != cluster.GetCAKeySecretName() {
		t.Fatalf("expected the key secret to be used, got %s", signing.Name)
	}
	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	after := assertSplit(t, cli, cluster)
	if !bytes.Equal(before.Data[certs.CAPrivateKeyKey], after.Data[certs.CAPrivateKeyKey]) {
		t.Fatal("CA key changed")
	}
}

func TestCAKeyRenewalSplit(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	r, cli := newCAKeyTestReconciler(cluster)
	ctx := context.Background()
	if err := r.setupPostgresPKI(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	before := assertSplit(t, cli, cluster)
	caBefore := getTestSecret(t, cli, cluster.GetServerCASecretName())

	// Every certificate is expiring when the threshold exceeds the duration
	oldThreshold := configuration.Current.ExpiringCheckThreshold
	configuration.Current.ExpiringCheckThreshold = 1000
	t.Cleanup(func() { configuration.Current.ExpiringCheckThreshold = oldThreshold })

	if _, err := r.ensureOperatorCASecret(ctx, cluster, cluster.GetServerCASecretName()); err != nil {
		t.Fatal(err)
	}
	after := assertSplit(t, cli, cluster)
	if bytes.Equal(before.Data[certs.CACertKey], after.Data[certs.CACertKey]) {
		t.Fatal("CA certificate was not renewed")
	}
	if !bytes.Equal(before.Data[certs.CAPrivateKeyKey], after.Data[certs.CAPrivateKeyKey]) {
		t.Fatal("renewal changed the CA key")
	}
	caAfter := getTestSecret(t, cli, cluster.GetServerCASecretName())
	if caAfter.ResourceVersion == caBefore.ResourceVersion {
		t.Fatal("CA secret resource version did not change")
	}
}

func TestCAKeyMissingKey(t *testing.T) {
	for _, separate := range []bool{false, true} {
		setSeparateCAKey(t, separate)
		cluster := newCAKeyTestCluster()
		legacy, _ := newLegacyCASecret(t, cluster)
		delete(legacy.Data, certs.CAPrivateKeyKey)
		r, cli := newCAKeyTestReconciler(cluster, legacy)

		if _, err := r.ensureOperatorCASecret(context.Background(), cluster,
			cluster.GetServerCASecretName()); err == nil {
			t.Fatalf("separate=%v: expected an error", separate)
		}
		assertSecretMissing(t, cli, cluster.GetCAKeySecretName())
		got := getTestSecret(t, cli, cluster.GetServerCASecretName())
		if !bytes.Equal(got.Data[certs.CACertKey], legacy.Data[certs.CACertKey]) {
			t.Fatalf("separate=%v: CA secret changed", separate)
		}
	}
}

// staleClient hides some secrets, like an informer cache lagging behind
type staleClient struct {
	client.Client
	hidden map[string]bool
}

func (c staleClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Secret); ok && c.hidden[key.Name] {
		return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestCAKeyStaleCacheDoesNotMintCA(t *testing.T) {
	for _, separate := range []bool{false, true} {
		setSeparateCAKey(t, separate)
		cluster := newCAKeyTestCluster()
		legacy, pair := newLegacyCASecret(t, cluster)
		r, cli := newCAKeyTestReconciler(cluster, legacy)
		r.Client = staleClient{Client: cli, hidden: map[string]bool{
			cluster.GetServerCASecretName(): true,
			cluster.GetCAKeySecretName():    true,
		}}

		signing, err := r.ensureOperatorCASecret(context.Background(), cluster, cluster.GetServerCASecretName())
		if err != nil {
			t.Fatalf("separate=%v: %v", separate, err)
		}
		if !bytes.Equal(signing.Data[certs.CAPrivateKeyKey], pair.Private) {
			t.Fatalf("separate=%v: a new CA was minted", separate)
		}
	}
}

func TestCAKeyStaleKeySecretOnMigration(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	legacy, pair := newLegacyCASecret(t, cluster)
	keySecret := pair.GenerateCASecret(cluster.Namespace, cluster.GetCAKeySecretName())
	r, cli := newCAKeyTestReconciler(cluster, legacy, keySecret)
	r.Client = staleClient{Client: cli, hidden: map[string]bool{cluster.GetCAKeySecretName(): true}}

	if _, err := r.ensureOperatorCASecret(context.Background(), cluster, cluster.GetServerCASecretName()); err != nil {
		t.Fatal(err)
	}
	got := assertSplit(t, cli, cluster)
	if !bytes.Equal(got.Data[certs.CAPrivateKeyKey], pair.Private) {
		t.Fatal("key secret changed")
	}
}

func TestCAKeyReservedName(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	cluster.Spec.Certificates = &apiv1.CertificatesConfiguration{ServerCASecret: cluster.GetCAKeySecretName()}
	r, _ := newCAKeyTestReconciler(cluster)

	if _, err := r.ensureOperatorCASecret(context.Background(), cluster, cluster.GetClientCASecretName()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestCAKeyUserProvidedCAUntouched(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	pair, err := certs.CreateRootCA("user", cluster.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	userCA := pair.GenerateCASecret(cluster.Namespace, "user-ca")
	cluster.Spec.Certificates = &apiv1.CertificatesConfiguration{
		ServerCASecret: userCA.Name,
		ClientCASecret: userCA.Name,
	}
	r, cli := newCAKeyTestReconciler(cluster, userCA)
	before := getTestSecret(t, cli, userCA.Name)

	if err := r.setupPostgresPKI(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}

	after := getTestSecret(t, cli, userCA.Name)
	if after.ResourceVersion != before.ResourceVersion {
		t.Fatal("user-provided CA secret was changed")
	}
	assertSecretMissing(t, cli, cluster.GetCAKeySecretName())
	assertSecretMissing(t, cli, cluster.Name+apiv1.DefaultServerCaSecretSuffix)
	assertLeafVerifies(t, cli, pair.Certificate, cluster.GetServerTLSSecretName(), x509.ExtKeyUsageServerAuth)
}

func TestClientCASigningSecret(t *testing.T) {
	cluster := newCAKeyTestCluster()
	legacy, _ := newLegacyCASecret(t, cluster)
	r, cli := newCAKeyTestReconciler(cluster, legacy)
	ctx := context.Background()

	got, err := r.getClientCASigningSecret(ctx, cluster)
	if err != nil || got.Name != cluster.GetClientCASecretName() {
		t.Fatalf("expected legacy fallback, got %v, %v", got, err)
	}

	setSeparateCAKey(t, true)
	if _, err := r.ensureOperatorCASecret(ctx, cluster, cluster.GetClientCASecretName()); err != nil {
		t.Fatal(err)
	}
	got, err = r.getClientCASigningSecret(ctx, cluster)
	if err != nil || got.Name != cluster.GetCAKeySecretName() {
		t.Fatalf("expected the key secret, got %v, %v", got, err)
	}

	// Pooler leaf certificates verify against the public CA
	cluster.Status.PoolerIntegrations = &apiv1.PoolerIntegrations{
		PgBouncerIntegration: apiv1.PgBouncerIntegrationStatus{Secrets: []string{"pooler-tls"}},
	}
	if err := r.reconcilePoolerSecrets(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	caCert := getTestSecret(t, cli, cluster.GetClientCASecretName()).Data[certs.CACertKey]
	assertLeafVerifies(t, cli, caCert, "pooler-tls", x509.ExtKeyUsageClientAuth)
}

func TestCAKeyMixedModeDefaultName(t *testing.T) {
	setSeparateCAKey(t, true)
	for _, server := range []bool{true, false} {
		cluster := newCAKeyTestCluster()
		legacy, pair := newLegacyCASecret(t, cluster)
		if server {
			cluster.Spec.Certificates = &apiv1.CertificatesConfiguration{ServerCASecret: legacy.Name}
		} else {
			cluster.Spec.Certificates = &apiv1.CertificatesConfiguration{ClientCASecret: legacy.Name}
		}
		r, cli := newCAKeyTestReconciler(cluster, legacy)
		ctx := context.Background()

		if err := r.setupPostgresPKI(ctx, cluster); err != nil {
			t.Fatalf("server=%v: %v", server, err)
		}
		got := getTestSecret(t, cli, legacy.Name)
		if !bytes.Equal(got.Data[certs.CAPrivateKeyKey], pair.Private) {
			t.Fatalf("server=%v: ca.key was removed", server)
		}
		assertSecretMissing(t, cli, cluster.GetCAKeySecretName())

		signing, err := r.getClientCASigningSecret(ctx, cluster)
		if err != nil || signing.Name != legacy.Name {
			t.Fatalf("server=%v: expected %s, got %v, %v", server, legacy.Name, signing, err)
		}
	}
}

// frozenSecretsClient serves secrets from a snapshot, like an informer
// cache that has not seen any write yet
type frozenSecretsClient struct {
	client.Client
	snapshot client.Client
}

func (c frozenSecretsClient) Get(
	ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption,
) error {
	if _, ok := obj.(*corev1.Secret); ok {
		return c.snapshot.Get(ctx, key, obj, opts...)
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestCAKeyMigrationWithStaleCache(t *testing.T) {
	setSeparateCAKey(t, true)
	cluster := newCAKeyTestCluster()
	legacy, pair := newLegacyCASecret(t, cluster)
	r, cli := newCAKeyTestReconciler(cluster, legacy)
	_, snapshot := newCAKeyTestReconciler(cluster, legacy.DeepCopy())
	r.Client = frozenSecretsClient{Client: cli, snapshot: snapshot}

	if err := r.setupPostgresPKI(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}
	got := assertSplit(t, cli, cluster)
	if !bytes.Equal(got.Data[certs.CAPrivateKeyKey], pair.Private) {
		t.Fatal("migration changed the CA key pair")
	}
}
