// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"errors"
	"testing"

	"github.com/vishvananda/netlink"
)

// The kernel can interrupt a list. A partial list must never be used.
func TestDump(t *testing.T) {
	calls := 0
	read := func(interrupted int) func() ([]int, error) {
		calls = 0
		return func() ([]int, error) {
			if calls++; calls <= interrupted {
				return []int{1}, netlink.ErrDumpInterrupted
			}
			return []int{1, 2}, nil
		}
	}
	if got, err := dump(read(2)); err != nil || len(got) != 2 || calls != 3 {
		t.Fatalf("%v %v after %d calls", got, err, calls)
	}
	if got, err := dump(read(100)); !errors.Is(err, netlink.ErrDumpInterrupted) || got != nil {
		t.Fatalf("%v %v", got, err)
	}
}
