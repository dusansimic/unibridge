// SPDX-License-Identifier: BSD-2-Clause

package driver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"testing"
)

func TestRefused(t *testing.T) {
	ntp := &RefusedError{Setting: "ntp_servers", Reason: "no NTP client"}
	for name, tc := range map[string]struct {
		err  error
		want *RefusedError // nil: temporary
	}{
		"nil":                      {nil, nil},
		"plain error":              {errors.New("switch down"), nil},
		"timeout":                  {fmt.Errorf("read: %w", context.DeadlineExceeded), nil},
		"refusal":                  {fmt.Errorf("plan: %w", ntp), ntp},
		"refusal without a reason": {&RefusedError{Setting: "timezone"}, &RefusedError{Setting: "timezone", Reason: "refused by the driver"}},
		"unsupported":              {errors.ErrUnsupported, &RefusedError{Reason: "unsupported operation"}},
		"unsupported by a socket":  {&net.OpError{Op: "read", Err: syscall.EOPNOTSUPP}, nil},
		"refusal after a timeout":  {fmt.Errorf("%w: %w", context.DeadlineExceeded, ntp), nil},
		"unsupported and canceled": {errors.Join(errors.ErrUnsupported, context.Canceled), nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := Refused(tc.err)
			if ok != (tc.want != nil) || ok && *got != *tc.want {
				t.Fatalf("got %+v %v, want %+v", got, ok, tc.want)
			}
		})
	}
}
