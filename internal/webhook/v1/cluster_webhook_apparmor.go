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
	"k8s.io/apimachinery/pkg/util/validation/field"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/utils"
)

// validateAppArmorAnnotations rejects an AppArmor annotation that cannot be
// set as the profile of a container.
func (v *ClusterCustomValidator) validateAppArmorAnnotations(r *apiv1.Cluster) field.ErrorList {
	invalid := utils.InvalidAppArmorAnnotations(r.Annotations)
	allErrs := make(field.ErrorList, 0, len(invalid))
	for _, annotation := range invalid {
		allErrs = append(allErrs, field.Invalid(
			field.NewPath("metadata", "annotations").Key(annotation),
			r.Annotations[annotation],
			"must be runtime/default, unconfined or localhost/<profile>",
		))
	}
	return allErrs
}
