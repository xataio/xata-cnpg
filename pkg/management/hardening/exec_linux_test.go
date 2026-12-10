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

package hardening

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	seccomp "github.com/elastic/go-seccomp-bpf"
	"golang.org/x/sys/unix"
)

// The tests start the test binary as a helper process, which calls Exec to
// run the test binary once more with the features applied. That second
// process runs the probes and prints one "name=result" line for each.
const (
	helperEnv         = "HARDENING_TEST_HELPER"
	helperFeaturesEnv = "HARDENING_TEST_FEATURES"
	helperFilterEnv   = "HARDENING_TEST_COREDUMP_FILTER"
)

// probes are the checks that the restricted helper process runs.
var probes = map[string]func() string{
	"no_new_privs": func() string { return prctlInt(unix.PR_GET_NO_NEW_PRIVS) },
	"coredump_filter": func() string {
		data, err := os.ReadFile("/proc/self/coredump_filter")
		if err != nil {
			return errName(err)
		}
		return strings.TrimSpace(string(data))
	},
	"mdwe": func() string { return prctlInt(unix.PR_GET_MDWE) },
	"mmap_wx": func() string {
		return mmapResult(unix.PROT_WRITE|unix.PROT_EXEC, unix.MAP_PRIVATE|unix.MAP_ANONYMOUS)
	},
	"mprotect_x": func() string {
		mem, err := unix.Mmap(-1, 0, pageSize, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANONYMOUS)
		if err != nil {
			return errName(err)
		}
		defer func() { _ = unix.Munmap(mem) }()
		return errName(unix.Mprotect(mem, unix.PROT_READ|unix.PROT_EXEC))
	},
	"memfd_create": func() string {
		fd, err := unix.MemfdCreate("probe", 0)
		if err == nil {
			_ = unix.Close(fd)
		}
		return errName(err)
	},
	"socket_packet": func() string { return socketResult(unix.AF_PACKET, unix.SOCK_RAW) },
	"socket_inet":   func() string { return socketResult(unix.AF_INET, unix.SOCK_STREAM) },
	"mmap_private_rw": func() string {
		return mmapResult(unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANONYMOUS)
	},
	"mmap_shared_rx": func() string {
		return mmapResult(unix.PROT_READ|unix.PROT_EXEC, unix.MAP_SHARED|unix.MAP_ANONYMOUS)
	},
	"mremap_dup": func() string {
		mem, err := unix.Mmap(-1, 0, pageSize, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED|unix.MAP_ANONYMOUS)
		if err != nil {
			return errName(err)
		}
		defer func() { _ = unix.Munmap(mem) }()
		// An old size of 0 makes a second mapping of the same pages.
		addr, _, errno := unix.Syscall6(unix.SYS_MREMAP,
			uintptr(unsafe.Pointer(&mem[0])), 0, pageSize, unix.MREMAP_MAYMOVE, 0, 0) //nolint:gosec // the mapping address
		if errno != 0 {
			return errName(errno)
		}
		_, _, _ = unix.Syscall(unix.SYS_MUNMAP, addr, pageSize, 0)
		return "ok"
	},
	"shmat_x": func() string {
		id, err := unix.SysvShmGet(unix.IPC_PRIVATE, pageSize, unix.IPC_CREAT|0o700)
		if err != nil {
			return "unavailable"
		}
		defer func() { _, _ = unix.SysvShmCtl(id, unix.IPC_RMID, nil) }()
		mem, err := unix.SysvShmAttach(id, 0, unix.SHM_RDONLY|shmExec)
		if err == nil {
			_ = unix.SysvShmDetach(mem)
		}
		return errName(err)
	},
}

const pageSize = 4096

// mmapResult maps anonymous memory and returns the result.
func mmapResult(prot, flags int) string {
	mem, err := unix.Mmap(-1, 0, pageSize, prot, flags)
	if err == nil {
		_ = unix.Munmap(mem)
	}
	return errName(err)
}

func TestHelperProcess(*testing.T) {
	switch os.Getenv(helperEnv) {
	case "exec":
		features, err := Parse(os.Getenv(helperFeaturesEnv))
		if err == nil {
			_ = os.Setenv(helperEnv, "probe")
			err = Exec(features, os.Getenv(helperFilterEnv), "/proc/self/exe",
				[]string{os.Args[0], "-test.run=^TestHelperProcess$"})
		}
		fmt.Printf("exec=%s %v\n", errName(err), err)
	case "probe":
		for name, probe := range probes {
			fmt.Printf("%s=%s\n", name, probe())
		}
	case "manager":
		err := ProtectManager(Features{NoDumpable})
		fmt.Printf("protect=%s\ndumpable=%s\nmanager_dumpable=%t\n",
			errName(err), prctlInt(unix.PR_GET_DUMPABLE), ManagerDumpable())
	default:
		return
	}
	os.Exit(0)
}

// runHelper runs the probes in a process that Exec started with the features
// and the core dump filter, and returns their results. It skips the test
// when Exec fails with an errno in skipOn.
func runHelper(t *testing.T, features Features, filter string, skipOn ...string) map[string]string {
	t.Helper()
	results := startHelper(t,
		helperEnv+"=exec", helperFeaturesEnv+"="+features.String(), helperFilterEnv+"="+filter)
	if execErr, failed := results["exec"]; failed {
		for _, skip := range skipOn {
			if strings.HasPrefix(execErr, skip+" ") {
				t.Skipf("Exec(%q): %s", features, execErr)
			}
		}
		t.Fatalf("Exec(%q): %s", features, execErr)
	}
	return results
}

// startHelper runs TestHelperProcess with env and returns the name=value
// lines of its output.
func startHelper(t *testing.T, env ...string) map[string]string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$") //nolint:gosec // the test binary
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helper process: %v\n%s", err, out)
	}
	results := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		if name, value, ok := strings.Cut(scanner.Text(), "="); ok {
			results[name] = value
		}
	}
	return results
}

// errName returns "ok" for a nil error, else the name of its errno.
func errName(err error) string {
	var errno unix.Errno
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &errno):
		return unix.ErrnoName(errno)
	default:
		return "error"
	}
}

func prctlInt(option int) string {
	value, err := unix.PrctlRetInt(option, 0, 0, 0, 0)
	if err != nil {
		return errName(err)
	}
	return strconv.Itoa(value)
}

// socketResult creates a socket and returns the result.
func socketResult(family, typ int) string {
	fd, err := unix.Socket(family, typ, 0)
	if err == nil {
		_ = unix.Close(fd)
	}
	return errName(err)
}

// expect checks the results of the probes in want.
func expect(t *testing.T, results, want map[string]string) {
	t.Helper()
	for name, value := range want {
		if got := results[name]; got != value {
			t.Errorf("%s: got %q, want %q", name, got, value)
		}
	}
}

func TestExecWithoutFeatures(t *testing.T) {
	expect(t, runHelper(t, nil, ""), map[string]string{
		"no_new_privs": "0", "mmap_wx": "ok", "mprotect_x": "ok",
	})
}

func TestExecCoredumpFilter(t *testing.T) {
	expect(t, runHelper(t, nil, "0x31"), map[string]string{"coredump_filter": "00000031"})
}

func TestProtectManager(t *testing.T) {
	expect(t, startHelper(t, helperEnv+"=manager"), map[string]string{
		"protect": "ok", "dumpable": "0", "manager_dumpable": "false",
	})
}

// The probes run after execve, so the restriction survives it.
func TestExecMDWE(t *testing.T) {
	expect(t, runHelper(t, Features{MDWE}, "", "EINVAL"), map[string]string{
		"mdwe":         strconv.Itoa(unix.PR_MDWE_REFUSE_EXEC_GAIN),
		"mmap_wx":      "EACCES",
		"mprotect_x":   "EACCES",
		"no_new_privs": "0",
	})
}

// seccompProbes are the probes that the seccomp policy denies.
var seccompProbes = []string{"memfd_create", "socket_packet"}

// memProbes are the probes of shared executable memory, which the seccomp
// policy denies with EACCES.
var memProbes = []string{"mmap_shared_rx", "mremap_dup", "shmat_x"}

// runSeccompHelper runs the probes with a seccomp feature. It skips the test
// when the kernel or the sandbox does not permit a seccomp filter.
func runSeccompHelper(t *testing.T, feature Feature) map[string]string {
	t.Helper()
	if !seccomp.Supported() {
		t.Skip("the kernel does not support seccomp filters")
	}
	return runHelper(t, Features{feature}, "", "EACCES", "EINVAL", "EPERM", "ENOSYS")
}

func TestExecSeccomp(t *testing.T) {
	results := runSeccompHelper(t, Seccomp)
	want := map[string]string{"no_new_privs": "1", "socket_inet": "ok"}
	for _, name := range seccompProbes {
		want[name] = "EPERM"
	}
	want["mmap_private_rw"] = "ok"
	for _, name := range memProbes {
		want[name] = "EACCES"
	}
	if results["shmat_x"] == "unavailable" {
		t.Log("System V shared memory is not available")
		delete(want, "shmat_x")
	}
	expect(t, results, want)
}

// In log mode the denied calls give the same results as without a filter.
func TestExecSeccompLog(t *testing.T) {
	results := runSeccompHelper(t, SeccompLog)
	baseline := runHelper(t, nil, "")
	want := map[string]string{"no_new_privs": "1", "socket_inet": "ok"}
	for _, name := range append(seccompProbes, memProbes...) {
		want[name] = baseline[name]
	}
	expect(t, results, want)
}
