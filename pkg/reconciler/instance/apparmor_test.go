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

package instance

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/utils"
)

// The API server rejects any change to the AppArmor annotations or profile
// of a running pod.
func TestClusterAnnotationsLeaveAppArmorOfRunningPod(t *testing.T) {
	const key = utils.AppArmorAnnotationPrefix + "/postgres"

	for name, podAnnotations := range map[string]map[string]string{
		"added":   nil,
		"changed": {key: "localhost/postgres-profile"},
	} {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod1", Annotations: podAnnotations},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "postgres"}}},
		}
		cluster := &apiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{key: "localhost/other-profile"}},
		}

		// The first call adds the operator's fixed annotations.
		updateClusterAnnotations(context.Background(), cluster, pod)
		if updateClusterAnnotations(context.Background(), cluster, pod) {
			t.Errorf("%s: the pod is modified on every call", name)
		}
		if got := pod.Annotations[key]; got != podAnnotations[key] {
			t.Errorf("%s: annotation is %q", name, got)
		}
		if pod.Spec.Containers[0].SecurityContext != nil {
			t.Errorf("%s: the security context was set", name)
		}
	}
}
