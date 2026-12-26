// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// runner runs one program of the device. Tests replace it with a fake.
type runner interface {
	// run returns the standard output. A secret goes only into stdin: each user of the device can read args.
	run(ctx context.Context, stdin, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) run(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // fixed program names, no shell
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	var ee *exec.ExitError
	// The messages of uci can quote its input, which has the keys.
	if errors.As(err, &ee) && name != "uci" {
		if line, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n"); line != "" {
			err = fmt.Errorf("%w: %s", err, line)
		}
	}
	return out, err
}

// run runs a program and masks the known passphrases in its error.
func (t *Target) run(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	out, err := t.sys.run(ctx, stdin, name, args...)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("%s: %w", name, ctxErr)
	}
	if err != nil {
		return out, fmt.Errorf("%s: %s", name, t.mask(err.Error()))
	}
	return out, nil
}

// addSecret keeps a passphrase for mask. A WPA key has 8 characters or more; a shorter text would mask other words.
func (t *Target) addSecret(key string) {
	if len(key) < 8 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.secrets[key] = true
}

func (t *Target) mask(s string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The longest first: a key can be the start of another one.
	for _, key := range slices.SortedFunc(maps.Keys(t.secrets), func(a, b string) int { return len(b) - len(a) }) {
		s = strings.ReplaceAll(s, key, "[redacted]")
	}
	return s
}

// ubus calls a method and decodes the answer.
func (t *Target) ubus(ctx context.Context, out any, args ...string) error {
	data, err := t.run(ctx, "", "ubus", append([]string{"-S", "call"}, args...)...)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, out) != nil { // without the error, the answer can have keys
		return fmt.Errorf("cannot read the answer of ubus call %s %s", args[0], args[1])
	}
	return nil
}

func (t *Target) path(p string) string { return filepath.Join(t.root, p) }

// readLine returns the content of a small file without the space around it, or "".
func (t *Target) readLine(p string) string {
	data, err := os.ReadFile(t.path(p))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// release is the name of the OpenWrt version.
func (t *Target) release() string {
	for line := range strings.Lines(t.readLine("/etc/openwrt_release")) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "DISTRIB_DESCRIPTION="); ok {
			return strings.Trim(v, `'"`)
		}
	}
	return ""
}
