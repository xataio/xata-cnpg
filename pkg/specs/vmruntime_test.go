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
	"encoding/json"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("VM runtime", func() {
	newCluster := func(annotations map[string]string) apiv1.Cluster {
		return apiv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "vm", Namespace: "default", Annotations: annotations},
			Spec:       apiv1.ClusterSpec{ImageName: "registry/postgres-vm:17-minimal-bookworm"},
		}
	}
	container := func(spec corev1.PodSpec, name string) *corev1.Container {
		for i := range spec.Containers {
			if spec.Containers[i].Name == name {
				return &spec.Containers[i]
			}
		}
		for i := range spec.InitContainers {
			if spec.InitContainers[i].Name == name {
				return &spec.InitContainers[i]
			}
		}
		return nil
	}

	It("leaves pods untouched without the annotation", func(ctx SpecContext) {
		pod, err := NewInstance(ctx, newCluster(nil), 1, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(container(pod.Spec, PostgresContainerName).Command[0]).To(Equal("/controller/manager"))
		Expect(container(pod.Spec, VMNetSetupContainerName)).To(BeNil())
	})

	It("wraps the postgres container in vmrun", func(ctx SpecContext) {
		pod, err := NewInstance(ctx, newCluster(map[string]string{
			VMRuntimeAnnotationName: "true",
			VMAccelAnnotationName:   "tcg",
		}), 1, true)
		Expect(err).NotTo(HaveOccurred())

		pg := container(pod.Spec, PostgresContainerName)
		Expect(pg.Command[:6]).To(Equal([]string{
			"/vm/bin/vmrun", "run", "--user=26:26", "--accel=tcg", "--work-dir=/run/vmrun",
			"--share=/var/lib/postgresql/data:/var/lib/postgresql/data:rw",
		}))
		Expect(pg.Command).To(ContainElement("--share=/controller:/controller:cow"))
		Expect(pg.Command).NotTo(ContainElement(ContainSubstring("/run:/run")))
		Expect(pg.Command).NotTo(ContainElement(ContainSubstring("/dev/shm")))
		Expect(pg.Command).To(ContainElements("--", "/controller/manager", "instance", "run"))

		Expect(*pg.SecurityContext.RunAsUser).To(BeEquivalentTo(0))
		Expect(*pg.SecurityContext.RunAsNonRoot).To(BeFalse())
		Expect(*pg.SecurityContext.Privileged).To(BeFalse())
		Expect(*pg.SecurityContext.AllowPrivilegeEscalation).To(BeFalse())
		Expect(pg.SecurityContext.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
		Expect(pg.SecurityContext.Capabilities.Add).NotTo(ContainElement(corev1.Capability("SYS_ADMIN")))
		Expect(pg.SecurityContext.Capabilities.Add).NotTo(ContainElement(corev1.Capability("NET_ADMIN")))

		Expect(pg.Resources.Limits).To(HaveKey(corev1.ResourceName("devices.xata.io/tun")))
		Expect(pg.Resources.Limits).To(HaveKey(corev1.ResourceName("devices.xata.io/vhost-net")))
		Expect(pg.Resources.Limits).NotTo(HaveKey(corev1.ResourceName("devices.xata.io/kvm")))
		Expect(pg.VolumeMounts).To(ContainElement(corev1.VolumeMount{Name: "vm-runtime", MountPath: "/run/vmrun"}))

		ns := container(pod.Spec, VMNetSetupContainerName)
		Expect(ns).NotTo(BeNil())
		Expect(*ns.SecurityContext.Privileged).To(BeTrue())
		Expect(ns.Image).To(Equal(pg.Image))
		Expect(ns.Command).To(ContainElements("--forward-port=5432", "--forward-port=9187", "--forward-port=8000"))

		// The stored pod spec (used for rolling-update diffs) includes the VM runtime.
		var stored corev1.PodSpec
		Expect(json.Unmarshal([]byte(pod.Annotations[utils.PodSpecAnnotationName]), &stored)).To(Succeed())
		Expect(container(stored, PostgresContainerName).Command[0]).To(Equal("/vm/bin/vmrun"))
	})

	It("requests /dev/kvm by default", func(ctx SpecContext) {
		pod, err := NewInstance(ctx, newCluster(map[string]string{VMRuntimeAnnotationName: "true"}), 1, true)
		Expect(err).NotTo(HaveOccurred())
		pg := container(pod.Spec, PostgresContainerName)
		Expect(pg.Command).To(ContainElement("--accel=kvm"))
		Expect(pg.Resources.Limits).To(HaveKey(corev1.ResourceName("devices.xata.io/kvm")))
	})

	It("confines the runner with the qemu-in-pod AppArmor profile unless disabled", func(ctx SpecContext) {
		pod, err := NewInstance(ctx, newCluster(map[string]string{VMRuntimeAnnotationName: "true"}), 1, true)
		Expect(err).NotTo(HaveOccurred())
		aa := container(pod.Spec, PostgresContainerName).SecurityContext.AppArmorProfile
		Expect(aa).NotTo(BeNil())
		Expect(aa.Type).To(Equal(corev1.AppArmorProfileTypeLocalhost))
		Expect(*aa.LocalhostProfile).To(Equal("qemu-in-pod"))

		pod, err = NewInstance(ctx, newCluster(map[string]string{
			VMRuntimeAnnotationName: "true", VMAppArmorAnnotationName: "false",
		}), 1, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(container(pod.Spec, PostgresContainerName).SecurityContext.AppArmorProfile).To(BeNil())
	})

	It("wraps jobs and is idempotent", func() {
		cluster := newCluster(map[string]string{VMRuntimeAnnotationName: "true"})
		cluster.Spec.Bootstrap = &apiv1.BootstrapConfiguration{InitDB: &apiv1.BootstrapInitDB{}}
		job := CreatePrimaryJobViaInitdb(cluster, 1)
		ApplyVMRuntimeToJob(&cluster, job)
		ApplyVMRuntimeToJob(&cluster, job)
		spec := job.Spec.Template.Spec
		c := spec.Containers[0]
		Expect(c.Command[0]).To(Equal("/vm/bin/vmrun"))
		Expect(c.Command).To(ContainElements("--", "/controller/manager", "instance", "init"))
		ns := container(spec, VMNetSetupContainerName)
		Expect(ns).NotTo(BeNil())
		Expect(ns.Command).To(Equal([]string{"/vm/bin/vmrun", "netsetup"}))
		count := 0
		for _, ic := range spec.InitContainers {
			if ic.Name == VMNetSetupContainerName {
				count++
			}
		}
		Expect(count).To(Equal(1))
	})

	It("gives the guest block PVCs as virtio-blk disks with block storage", func(ctx SpecContext) {
		cluster := newCluster(map[string]string{
			VMRuntimeAnnotationName: "true",
			VMStorageAnnotationName: VMStorageBlock,
		})
		pod, err := NewInstance(ctx, cluster, 1, true)
		Expect(err).NotTo(HaveOccurred())

		pg := container(pod.Spec, PostgresContainerName)
		Expect(pg.Command).To(ContainElement(
			"--disk=pgdata:/dev/xata-vm/pgdata:/var/lib/postgresql/data:xfs"))
		Expect(pg.Command).NotTo(ContainElement(ContainSubstring("--share=/var/lib/postgresql/data")))
		Expect(pg.Command).To(ContainElement("--share=/controller:/controller:cow"))
		Expect(pg.VolumeDevices).To(ConsistOf(corev1.VolumeDevice{Name: "pgdata", DevicePath: "/dev/xata-vm/pgdata"}))
		for _, c := range append(pod.Spec.InitContainers, pod.Spec.Containers...) {
			for _, m := range c.VolumeMounts {
				Expect(m.Name).NotTo(Equal("pgdata"), "container %s mounts the block PVC", c.Name)
			}
		}

		cluster.Spec.Bootstrap = &apiv1.BootstrapConfiguration{InitDB: &apiv1.BootstrapInitDB{}}
		job := CreatePrimaryJobViaInitdb(cluster, 1)
		ApplyVMRuntimeToJob(&cluster, job)
		Expect(job.Spec.Template.Spec.Containers[0].VolumeDevices).To(HaveLen(1))
		Expect(job.Spec.Template.Spec.Containers[0].Command).To(ContainElement(ContainSubstring("--disk=pgdata:")))

		pvc := &corev1.PersistentVolumeClaim{}
		ApplyVMRuntimeToPVC(&cluster, pvc)
		Expect(*pvc.Spec.VolumeMode).To(Equal(corev1.PersistentVolumeBlock))
	})

	It("keeps filesystem PVCs without block storage", func(ctx SpecContext) {
		for _, annotations := range []map[string]string{
			{VMRuntimeAnnotationName: "true"},
			{VMStorageAnnotationName: VMStorageBlock},
		} {
			cluster := newCluster(annotations)
			pvc := &corev1.PersistentVolumeClaim{}
			ApplyVMRuntimeToPVC(&cluster, pvc)
			Expect(pvc.Spec.VolumeMode).To(BeNil())
		}
	})
})
