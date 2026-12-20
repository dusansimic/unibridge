// SPDX-License-Identifier: BSD-2-Clause

//go:build !unix

package serve

import (
	"errors"
	"net"
)

func listenUnix(string) (net.Listener, error) {
	return nil, errors.New("serve: unix sockets are not supported on this platform")
}
