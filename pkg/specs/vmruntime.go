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
	"regexp"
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
	// VMStorageAnnotationName set to "block" gives the guest its PVCs as
	// virtio-blk disks: the PVCs are created with volumeMode Block and the
	// guest mounts their filesystem itself (vmrun creates it on a blank
	// volume). The default ("virtiofs") mounts the PVCs on the host and shares
	// them into the guest. Only for new instances: an existing PVC keeps its
	// volume mode, and its pod won't start with the other mode.
	VMStorageAnnotationName = "xata.io/vm-storage"
	// VMStorageBlock is the VMStorageAnnotationName value for block storage.
	VMStorageBlock = "block"

	// VMNetSetupContainerName is the privileged init container that prepares
	// the pod network namespace (bridge, tap, nftables) and exits.
	VMNetSetupContainerName = "vm-netsetup"

	vmRunBinary    = "/vm/bin/vmrun"
	vmWorkVolume   = "vm-runtime"
	vmWorkDir      = "/run/vmrun"
	vmDeviceDomain = "devices.xata.io"

	vmAppArmorProfile = "qemu-in-pod"

	// vmBlockFSType is the filesystem of block PVCs, the same as xatastor
	// creates for filesystem PVCs, so a snapshot of either can be mounted.
	vmBlockFSType = "xfs"
	// vmBlockDeviceDir is where block PVCs appear in the runner container.
	vmBlockDeviceDir = "/dev/xata-vm"
)

// vmDiskSerial is the virtio-blk serial vmrun accepts (and the guest finds
// the disk by).
var vmDiskSerial = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,20}$`)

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

// IsVMBlockStorage tells whether the cluster gives its VMs block PVCs.
func IsVMBlockStorage(cluster *apiv1.Cluster) bool {
	return IsVMRuntimeEnabled(cluster) && cluster.Annotations[VMStorageAnnotationName] == VMStorageBlock
}

// ApplyVMRuntimeToPVC makes a new PVC a block volume, if the cluster uses
// block storage for its VMs.
func ApplyVMRuntimeToPVC(cluster *apiv1.Cluster, pvc *corev1.PersistentVolumeClaim) {
	if !IsVMBlockStorage(cluster) {
		return
	}
	pvc.Spec.VolumeMode = ptr.To(corev1.PersistentVolumeBlock)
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

// collectPVCVolumes returns the names of the pod's PVC and ephemeral volumes.
func collectPVCVolumes(spec *corev1.PodSpec) map[string]bool {
	pvcVolumes := map[string]bool{}
	for _, v := range spec.Volumes {
		if v.PersistentVolumeClaim != nil || v.Ephemeral != nil {
			pvcVolumes[v.Name] = true
		}
	}
	return pvcVolumes
}

// dropBlockPVCsFromCompanions removes the block PVC mounts from every init
// container and from every non-guest container (the one at keepIdx keeps them):
// only the guest can use a block PVC, and bootstrap-controller only copies the
// manager.
func dropBlockPVCsFromCompanions(spec *corev1.PodSpec, keepIdx int, pvcVolumes map[string]bool) {
	for i := range spec.InitContainers {
		dropVolumeMounts(&spec.InitContainers[i], pvcVolumes)
	}
	for i := range spec.Containers {
		if i != keepIdx {
			dropVolumeMounts(&spec.Containers[i], pvcVolumes)
		}
	}
}

// vmVolumeArgs maps c's volume mounts to vmrun --disk (virtio-blk, for block
// PVCs) and --share (virtiofs) arguments, rewriting c.VolumeMounts and
// c.VolumeDevices to match. PVCs (PGDATA, WAL, tablespaces) are read-write;
// /controller is copy-on-write (the instance manager writes certificates and
// its socket dir there); everything else is read-only. /run, /tmp and /dev/shm
// are guest-local.
func vmVolumeArgs(c *corev1.Container, pvcVolumes map[string]bool, block bool) []string {
	args := make([]string, 0, 2*len(c.VolumeMounts))
	mounts := c.VolumeMounts[:0:0]
	for _, m := range c.VolumeMounts {
		if block && pvcVolumes[m.Name] && !m.ReadOnly && vmDiskSerial.MatchString(m.Name) {
			// The PVC becomes a virtio-blk disk. The device arrives already
			// formatted: the xatastor CSI driver runs mkfs host-side (gated
			// by the volume's source, so restores are never reformatted).
			device := vmBlockDeviceDir + "/" + m.Name
			c.VolumeDevices = append(c.VolumeDevices, corev1.VolumeDevice{Name: m.Name, DevicePath: device})
			args = append(args, fmt.Sprintf("--disk=%s:%s:%s:%s", m.Name, device, m.MountPath, vmBlockFSType))
			continue
		}
		mounts = append(mounts, m)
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
		args = append(args, fmt.Sprintf("--share=%s:%s:%s", m.MountPath, m.MountPath, mode))
	}
	c.VolumeMounts = mounts
	return args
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

	command := make([]string, 0, 8+2*len(c.VolumeMounts))
	command = append(command,
		vmRunBinary, "run",
		fmt.Sprintf("--user=%d:%d", cluster.GetPostgresUID(), cluster.GetPostgresGID()),
		"--accel="+accel,
		"--work-dir="+vmWorkDir,
	)

	// Map the container's volume mounts to virtio-blk disks (block storage) or
	// virtiofs shares.
	pvcVolumes := collectPVCVolumes(spec)
	block := IsVMBlockStorage(cluster)
	if block {
		dropBlockPVCsFromCompanions(spec, idx, pvcVolumes)
	}
	command = append(command, vmVolumeArgs(c, pvcVolumes, block)...)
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

// dropVolumeMounts removes the container's mounts of the given volumes.
func dropVolumeMounts(c *corev1.Container, volumes map[string]bool) {
	mounts := c.VolumeMounts[:0:0]
	for _, m := range c.VolumeMounts {
		if !volumes[m.Name] {
			mounts = append(mounts, m)
		}
	}
	c.VolumeMounts = mounts
}
