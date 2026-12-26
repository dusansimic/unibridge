// SPDX-License-Identifier: BSD-2-Clause

//go:build !linux

package netnstest

import "testing"

func run(t *testing.T) {
	t.Helper()
	t.Skip("network namespaces need Linux")
}
