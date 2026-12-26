// SPDX-License-Identifier: BSD-2-Clause

//go:build linux

package netnstest

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// run starts the test binary again for the test t only, in new user and network namespaces.
func run(t *testing.T) {
	t.Helper()
	parent, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		unavailable(t, "no network namespaces: %v", err)
	}
	parts := strings.Split(t.Name(), "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], //nolint:gosec // the test binary itself
		"-test.run="+strings.Join(parts, "/"), "-test.v", "-test.count=1", "-test.timeout=2m")
	cmd.Env = append(os.Environ(), envChild+"=1", envParent+"="+parent)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	switch {
	case cmd.Process == nil:
		unavailable(t, "cannot create the namespaces: %v", err)
	case err != nil:
		t.Fatalf("the test in the namespace failed: %v\n%s", err, out)
	case strings.Contains(string(out), "--- SKIP: "+t.Name()+" ("):
		t.Skipf("skipped in the namespace:\n%s", out)
	case !strings.Contains(string(out), "--- PASS: "+t.Name()+" ("):
		t.Fatalf("the test did not run in the namespace:\n%s", out)
	}
}
