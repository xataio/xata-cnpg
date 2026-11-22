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
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	appArmorRuntimeDefault  = "runtime/default"
	appArmorUnconfined      = "unconfined"
	appArmorLocalhostPrefix = "localhost/"
)

// SetAppArmorProfiles sets securityContext.appArmorProfile on each container
// that has an AppArmor annotation on the cluster.
//
// The profile is part of the pod spec, so a changed profile causes a rollout.
//
// An invalid value cannot be set as a profile. It is copied to the pod
// annotations instead, and the API server or the kubelet then rejects the
// pod.
func SetAppArmorProfiles(object *metav1.ObjectMeta, spec *corev1.PodSpec, clusterAnnotations map[string]string) {
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for i := range containers {
			annotation := AppArmorAnnotationPrefix + "/" + containers[i].Name
			value, ok := clusterAnnotations[annotation]
			if !ok {
				continue
			}

			profile := appArmorProfileFromAnnotation(value)
			if profile == nil {
				if object.Annotations == nil {
					object.Annotations = make(map[string]string)
				}
				object.Annotations[annotation] = value
				continue
			}

			if containers[i].SecurityContext == nil {
				containers[i].SecurityContext = &corev1.SecurityContext{}
			}
			containers[i].SecurityContext.AppArmorProfile = profile
		}
	}
}

// appArmorProfileFromAnnotation translates the value of an AppArmor
// annotation. It returns nil for an invalid value.
func appArmorProfileFromAnnotation(value string) *corev1.AppArmorProfile {
	switch {
	case value == appArmorRuntimeDefault:
		return &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeRuntimeDefault}
	case value == appArmorUnconfined:
		return &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined}
	case strings.HasPrefix(value, appArmorLocalhostPrefix):
		name := strings.TrimPrefix(value, appArmorLocalhostPrefix)
		if name == "" || strings.TrimSpace(name) != name {
			return nil
		}
		return &corev1.AppArmorProfile{
			Type:             corev1.AppArmorProfileTypeLocalhost,
			LocalhostProfile: &name,
		}
	default:
		return nil
	}
}

// InvalidAppArmorAnnotations returns the sorted names of the AppArmor
// annotations with an invalid value.
func InvalidAppArmorAnnotations(annotations map[string]string) []string {
	var invalid []string
	for annotation, value := range annotations {
		if !strings.HasPrefix(annotation, AppArmorAnnotationPrefix+"/") {
			continue
		}
		if appArmorProfileFromAnnotation(value) == nil {
			invalid = append(invalid, annotation)
		}
	}
	slices.Sort(invalid)
	return invalid
}
