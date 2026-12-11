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

package majorupgrade

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/specs"
	"github.com/xataio/xata-cnpg/pkg/utils"
)

func TestMajorUpgradeJobAppArmorProfile(t *testing.T) {
	cluster := &apiv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{
			Name: "cluster",
			Annotations: map[string]string{
				utils.AppArmorAnnotationPrefix + "/major-upgrade":        "localhost/job-profile",
				utils.AppArmorAnnotationPrefix + "/prepare":              "localhost/job-profile",
				utils.AppArmorAnnotationPrefix + "/bootstrap-controller": "localhost/job-profile",
			},
		},
		Status: apiv1.ClusterStatus{
			PGDataImageInfo: &apiv1.ImageInfo{Image: "postgres:16", MajorVersion: 16},
		},
	}

	job := createMajorUpgradeJobDefinition(cluster, 1)

	spec := job.Spec.Template.Spec
	containers := append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...)
	want := map[string]bool{"major-upgrade": true, "prepare": true, specs.BootstrapControllerContainerName: true}
	for _, c := range containers {
		if !want[c.Name] {
			t.Errorf("unexpected container %s", c.Name)
			continue
		}
		delete(want, c.Name)
		profile := c.SecurityContext.AppArmorProfile
		if profile == nil || profile.LocalhostProfile == nil || *profile.LocalhostProfile != "job-profile" {
			t.Errorf("container %s: got %v", c.Name, profile)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing containers: %v", want)
	}
}
