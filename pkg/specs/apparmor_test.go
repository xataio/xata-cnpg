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

package specs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/utils"
)

func appArmorCluster(annotations map[string]string) apiv1.Cluster {
	return apiv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster", Namespace: "default", Annotations: annotations},
	}
}

func localhostProfile(t *testing.T, containers []corev1.Container, name string) string {
	t.Helper()
	for _, c := range containers {
		if c.Name != name {
			continue
		}
		if c.SecurityContext == nil || c.SecurityContext.AppArmorProfile == nil {
			return ""
		}
		if c.SecurityContext.AppArmorProfile.Type != corev1.AppArmorProfileTypeLocalhost {
			t.Fatalf("container %s: profile type %s", name, c.SecurityContext.AppArmorProfile.Type)
		}
		return *c.SecurityContext.AppArmorProfile.LocalhostProfile
	}
	t.Fatalf("no container %s", name)
	return ""
}

func TestInstancePodAppArmorProfile(t *testing.T) {
	cluster := appArmorCluster(map[string]string{
		utils.AppArmorAnnotationPrefix + "/postgres": "localhost/postgres-profile",
	})

	pod, err := NewInstance(context.Background(), cluster, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := localhostProfile(t, pod.Spec.Containers, PostgresContainerName); got != "postgres-profile" {
		t.Errorf("postgres: got %q", got)
	}
	if got := localhostProfile(t, pod.Spec.InitContainers, BootstrapControllerContainerName); got != "" {
		t.Errorf("bootstrap-controller: got %q", got)
	}
	for key := range pod.Annotations {
		if key == utils.AppArmorAnnotationPrefix+"/postgres" {
			t.Error("the pod has the AppArmor annotation")
		}
	}

	// The rollout compares the stored pod spec, so the profile must be in it.
	var stored corev1.PodSpec
	if err := json.Unmarshal([]byte(pod.Annotations[utils.PodSpecAnnotationName]), &stored); err != nil {
		t.Fatal(err)
	}
	if got := localhostProfile(t, stored.Containers, PostgresContainerName); got != "postgres-profile" {
		t.Errorf("stored pod spec: got %q", got)
	}

	for name, annotations := range map[string]map[string]string{
		"changed": {utils.AppArmorAnnotationPrefix + "/postgres": "localhost/other-profile"},
		"removed": nil,
	} {
		target, err := NewInstance(context.Background(), appArmorCluster(annotations), 1, true)
		if err != nil {
			t.Fatal(err)
		}
		match, diff := ComparePodSpecs(stored, target.Spec)
		if match || diff != "containers: container postgres differs in security-context" {
			t.Errorf("%s: match %v, diff %q", name, match, diff)
		}
	}

	target, err := NewInstance(context.Background(), cluster, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if match, diff := ComparePodSpecs(stored, target.Spec); !match {
		t.Errorf("unchanged: diff %q", diff)
	}
}

func TestJobAppArmorProfile(t *testing.T) {
	cluster := appArmorCluster(map[string]string{
		utils.AppArmorAnnotationPrefix + "/postgres":             "localhost/postgres-profile",
		utils.AppArmorAnnotationPrefix + "/initdb":               "localhost/job-profile",
		utils.AppArmorAnnotationPrefix + "/join":                 "localhost/job-profile",
		utils.AppArmorAnnotationPrefix + "/full-recovery":        "localhost/job-profile",
		utils.AppArmorAnnotationPrefix + "/pgbasebackup":         "localhost/job-profile",
		utils.AppArmorAnnotationPrefix + "/snapshot-recovery":    "localhost/job-profile",
		utils.AppArmorAnnotationPrefix + "/bootstrap-controller": "localhost/bootstrap-profile",
	})

	roles := []jobRole{
		jobRoleInitDB, jobRoleJoin, jobRoleFullRecovery, jobRolePGBaseBackup, jobRoleSnapshotRecovery,
	}
	for _, role := range roles {
		job := CreatePrimaryJob(cluster, 1, role, nil)
		spec := job.Spec.Template.Spec
		if got := localhostProfile(t, spec.Containers, string(role)); got != "job-profile" {
			t.Errorf("%s: got %q", role, got)
		}
		if got := localhostProfile(t, spec.InitContainers, BootstrapControllerContainerName); got != "bootstrap-profile" {
			t.Errorf("%s: bootstrap-controller: got %q", role, got)
		}
		for _, annotations := range []map[string]string{job.Annotations, job.Spec.Template.Annotations} {
			for key := range annotations {
				if strings.HasPrefix(key, utils.AppArmorAnnotationPrefix) {
					t.Errorf("%s: the Job has the annotation %s", role, key)
				}
			}
		}
	}

	job := CreatePrimaryJob(appArmorCluster(map[string]string{
		utils.AppArmorAnnotationPrefix + "/postgres": "localhost/postgres-profile",
	}), 1, jobRoleInitDB, nil)
	if got := localhostProfile(t, job.Spec.Template.Spec.Containers, "initdb"); got != "" {
		t.Errorf("initdb with the postgres annotation only: got %q", got)
	}
}
