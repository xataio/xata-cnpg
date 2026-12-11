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

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/utils"
)

func TestValidateAppArmorAnnotations(t *testing.T) {
	v := &ClusterCustomValidator{}
	cluster := &apiv1.Cluster{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
		utils.AppArmorAnnotationPrefix + "/postgres": "localhost/postgres-profile",
		utils.AppArmorAnnotationPrefix + "/initdb":   "runtime/default",
		utils.AppArmorAnnotationPrefix + "/join":     "unconfined",
	}}}
	if errs := v.validateAppArmorAnnotations(cluster); len(errs) != 0 {
		t.Errorf("valid annotations: %v", errs)
	}

	cluster.Annotations[utils.AppArmorAnnotationPrefix+"/postgres"] = "postgres-profile"
	errs := v.validateAppArmorAnnotations(cluster)
	if len(errs) != 1 {
		t.Fatalf("got %d errors: %v", len(errs), errs)
	}
	want := "metadata.annotations[" + utils.AppArmorAnnotationPrefix + "/postgres]"
	if errs[0].Field != want {
		t.Errorf("field: got %s, want %s", errs[0].Field, want)
	}
}
