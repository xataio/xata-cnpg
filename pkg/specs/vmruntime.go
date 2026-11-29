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
	"fmt"
	"strconv"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/postgres"
)

// EXPERIMENTAL (qemu-in-pod PoC): run the instance manager and Postgres
// inside a QEMU/KVM guest started by `vmrun` in the postgres container.
// The image (spec.imageName) must be a VM image built by qemu-in-pod
// (image/vm.Dockerfile): Postgres only exists inside the guest.
const (
	// VMRuntimeAnnotationName enables the VM runtime when set to "true".
	VMRuntimeAnnotationName = "xata.io/vm-runtime"
	// VMAccelAnnotationName selects the accelerator: "kvm" (default) or "tcg"
	// (software emulation, for local testing without /dev/kvm).
	VMAccelAnnotationName = "xata.io/vm-accel"
	// VMAppArmorAnnotationName set to "false" drops the runner's AppArmor
	// profile, for nodes without AppArmor (e.g. OrbStack). By default the
	// runner uses the Localhost profile vmAppArmorProfile, which must be
	// loaded on every node (qemu-in-pod deploy/apparmor). containerd's default
	// profile denies signals inside the container on Ubuntu 25.04+ hosts
	// (stacked "//&unconfined" labels), which kills QEMU at startup.
	VMAppArmorAnnotationName = "xata.io/vm-apparmor"

	// VMNetSetupContainerName is the privileged init container that prepares
	// the pod network namespace (bridge, tap, nftables) and exits.
	VMNetSetupContainerName = "vm-netsetup"

	vmRunBinary    = "/vm/bin/vmrun"
	vmWorkVolume   = "vm-runtime"
	vmWorkDir      = "/run/vmrun"
	vmDeviceDomain = "devices.xata.io"

	vmAppArmorProfile = "qemu-in-pod"
)

// vmRuntimeCapabilities is the minimal capability set vmrun, QEMU
// (privilege drop, chroot) and virtiofsd (serving files as the guest user)
// need. The container is not privileged.
var vmRuntimeCapabilities = []corev1.Capability{
	"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "SETUID", "SETGID", "SETPCAP", "SYS_CHROOT", "KILL",
}

// IsVMRuntimeEnabled tells whether the cluster runs its instances in VMs.
func IsVMRuntimeEnabled(cluster *apiv1.Cluster) bool {
	return cluster.Annotations[VMRuntimeAnnotationName] == "true"
}

// ApplyVMRuntimeToJob wraps the job's container in the VM runtime, if enabled.
// Must be called after every change to the job's volumes and mounts.
func ApplyVMRuntimeToJob(cluster *apiv1.Cluster, job *batchv1.Job) {
	if !IsVMRuntimeEnabled(cluster) || len(job.Spec.Template.Spec.Containers) == 0 {
		return
	}
	applyVMRuntime(cluster, &job.Spec.Template.Spec, job.Spec.Template.Spec.Containers[0].Name)
}

// applyVMRuntimeToPod wraps the postgres container in the VM runtime, if enabled.
func applyVMRuntimeToPod(cluster *apiv1.Cluster, pod *corev1.Pod) {
	if !IsVMRuntimeEnabled(cluster) {
		return
	}
	applyVMRuntime(cluster, &pod.Spec, PostgresContainerName)
}

func applyVMRuntime(cluster *apiv1.Cluster, spec *corev1.PodSpec, containerName string) {
	idx := -1
	for i := range spec.Containers {
		if spec.Containers[i].Name == containerName {
			idx = i
		}
	}
	if idx < 0 {
		return
	}
	c := &spec.Containers[idx]
	if len(c.Command) > 0 && c.Command[0] == vmRunBinary {
		return // already applied
	}
	accel := cluster.Annotations[VMAccelAnnotationName]
	if accel != "tcg" {
		accel = "kvm"
	}

	// Map the container's volume mounts to virtiofs shares. PVCs (PGDATA, WAL,
	// tablespaces) are read-write; /controller is copy-on-write (the instance
	// manager writes certificates and its socket dir there); everything else
	// is read-only. /run, /tmp and /dev/shm are guest-local.
	pvcVolumes := map[string]bool{}
	for _, v := range spec.Volumes {
		if v.PersistentVolumeClaim != nil || v.Ephemeral != nil {
			pvcVolumes[v.Name] = true
		}
	}
	command := []string{
		vmRunBinary, "run",
		fmt.Sprintf("--user=%d:%d", cluster.GetPostgresUID(), cluster.GetPostgresGID()),
		"--accel=" + accel,
		"--work-dir=" + vmWorkDir,
	}
	for _, m := range c.VolumeMounts {
		switch m.MountPath {
		case "/run", "/tmp", "/dev/shm":
			continue
		}
		mode := "ro"
		switch {
		case m.MountPath == postgres.ScratchDataDirectory:
			mode = "cow"
		case pvcVolumes[m.Name] && !m.ReadOnly:
			mode = "rw"
		}
		command = append(command, fmt.Sprintf("--share=%s:%s:%s", m.MountPath, m.MountPath, mode))
	}
	command = append(command, "--")
	c.Command = append(command, c.Command...)

	// vmrun's private socket directory. A separate volume, because /run and
	// /controller are the same emptyDir and /controller is shared with the guest.
	spec.Volumes = append(spec.Volumes, corev1.Volume{
		Name: vmWorkVolume,
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: ptr.To(resource.MustParse("16Mi")),
		}},
	})
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: vmWorkVolume, MountPath: vmWorkDir})

	// Unprivileged runner: root in the container, minimal capabilities.
	sc := &corev1.SecurityContext{}
	if c.SecurityContext != nil {
		sc = c.SecurityContext.DeepCopy()
	}
	sc.RunAsUser = ptr.To(int64(0))
	sc.RunAsGroup = ptr.To(int64(0))
	sc.RunAsNonRoot = ptr.To(false)
	sc.Privileged = ptr.To(false)
	sc.AllowPrivilegeEscalation = ptr.To(false)
	sc.ReadOnlyRootFilesystem = ptr.To(true)
	sc.Capabilities = &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}, Add: vmRuntimeCapabilities}
	if cluster.Annotations[VMAppArmorAnnotationName] != "false" {
		sc.AppArmorProfile = &corev1.AppArmorProfile{
			Type:             corev1.AppArmorProfileTypeLocalhost,
			LocalhostProfile: ptr.To(vmAppArmorProfile),
		}
	}
	c.SecurityContext = sc

	// Devices via the device plugin instead of a privileged container.
	res := c.Resources.DeepCopy()
	if res.Limits == nil {
		res.Limits = corev1.ResourceList{}
	}
	devices := []string{"tun", "vhost-net"}
	if accel == "kvm" {
		devices = append(devices, "kvm")
	}
	for _, d := range devices {
		res.Limits[corev1.ResourceName(vmDeviceDomain+"/"+d)] = resource.MustParse("1")
	}
	c.Resources = *res

	// Short-lived privileged init container preparing the network namespace.
	netsetup := []string{vmRunBinary, "netsetup"}
	for _, p := range c.Ports {
		if p.Protocol == "" || p.Protocol == corev1.ProtocolTCP {
			netsetup = append(netsetup, "--forward-port="+strconv.Itoa(int(p.ContainerPort)))
		}
	}
	spec.InitContainers = append(spec.InitContainers, corev1.Container{
		Name:            VMNetSetupContainerName,
		Image:           c.Image,
		ImagePullPolicy: c.ImagePullPolicy,
		Command:         netsetup,
		Env: []corev1.EnvVar{{
			Name:      "HOST_IP",
			ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.hostIP"}},
		}},
		SecurityContext: &corev1.SecurityContext{
			Privileged:   ptr.To(true),
			RunAsUser:    ptr.To(int64(0)),
			RunAsGroup:   ptr.To(int64(0)),
			RunAsNonRoot: ptr.To(false),
		},
	})
}
