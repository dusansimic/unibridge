// SPDX-License-Identifier: BSD-2-Clause

//go:build unix

package serve

import (
	"fmt"
	"net"
	"os"
)

// listenUnix binds a unix socket and sets its mode to 0600.
func listenUnix(path string) (net.Listener, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("serve: listen unix %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("serve: chmod socket: %w", err)
	}
	return ln, nil
}
