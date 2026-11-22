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

package utils

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func TestAppArmorProfileFromAnnotation(t *testing.T) {
	tests := []struct {
		value string
		want  *corev1.AppArmorProfile
	}{
		{"runtime/default", &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeRuntimeDefault}},
		{"unconfined", &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined}},
		{"localhost/custom-profile", &corev1.AppArmorProfile{
			Type:             corev1.AppArmorProfileTypeLocalhost,
			LocalhostProfile: ptr.To("custom-profile"),
		}},
		{"localhost/", nil},
		{"localhost/ name", nil},
		{"localhost", nil},
		{"custom-profile", nil},
		{"", nil},
	}
	for _, tt := range tests {
		if got := appArmorProfileFromAnnotation(tt.value); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%q: got %v, want %v", tt.value, got, tt.want)
		}
	}
}

func TestSetAppArmorProfiles(t *testing.T) {
	spec := &corev1.PodSpec{
		InitContainers: []corev1.Container{{Name: "bootstrap-controller"}},
		Containers: []corev1.Container{
			{Name: "postgres", SecurityContext: &corev1.SecurityContext{RunAsNonRoot: ptr.To(true)}},
			{Name: "sidecar"},
			{Name: "broken"},
		},
	}
	object := &metav1.ObjectMeta{}

	SetAppArmorProfiles(object, spec, map[string]string{
		AppArmorAnnotationPrefix + "/postgres":             "localhost/postgres-profile",
		AppArmorAnnotationPrefix + "/bootstrap-controller": "runtime/default",
		AppArmorAnnotationPrefix + "/broken":               "postgres-profile",
		AppArmorAnnotationPrefix + "/absent":               "runtime/default",
		"other":                                            "value",
	})

	postgres := spec.Containers[0].SecurityContext
	if postgres.AppArmorProfile == nil || postgres.AppArmorProfile.Type != corev1.AppArmorProfileTypeLocalhost ||
		*postgres.AppArmorProfile.LocalhostProfile != "postgres-profile" {
		t.Errorf("postgres: got %v", postgres.AppArmorProfile)
	}
	if postgres.RunAsNonRoot == nil {
		t.Error("postgres: the security context was replaced")
	}
	bootstrap := spec.InitContainers[0].SecurityContext
	if bootstrap == nil || bootstrap.AppArmorProfile.Type != corev1.AppArmorProfileTypeRuntimeDefault {
		t.Errorf("bootstrap-controller: got %v", bootstrap)
	}
	if spec.Containers[1].SecurityContext != nil {
		t.Errorf("sidecar: got %v", spec.Containers[1].SecurityContext)
	}

	// The API server rejects a pod with an invalid annotation.
	if spec.Containers[2].SecurityContext != nil {
		t.Errorf("broken: got %v", spec.Containers[2].SecurityContext)
	}
	want := map[string]string{AppArmorAnnotationPrefix + "/broken": "postgres-profile"}
	if !reflect.DeepEqual(object.Annotations, want) {
		t.Errorf("annotations: got %v, want %v", object.Annotations, want)
	}
}

func TestInvalidAppArmorAnnotations(t *testing.T) {
	got := InvalidAppArmorAnnotations(map[string]string{
		AppArmorAnnotationPrefix + "/postgres": "localhost/postgres-profile",
		AppArmorAnnotationPrefix + "/join":     "postgres-profile",
		AppArmorAnnotationPrefix + "/initdb":   "localhost/",
		"other":                                "value",
	})
	want := []string{AppArmorAnnotationPrefix + "/initdb", AppArmorAnnotationPrefix + "/join"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
