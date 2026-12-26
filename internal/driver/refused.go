// SPDX-License-Identifier: BSD-2-Clause

package driver

import (
	"context"
	"errors"
	"syscall"
)

// RefusedError is the answer of PlanPorts, PlanSystem or PlanWireless to settings that the device or the driver can never take.
// Core reports it as a commit error and does not try again. It treats each other error as temporary and plans the
// push again later, so never use RefusedError for a device that does not answer.
type RefusedError struct {
	// Setting is the field of SystemConfig that PlanSystem refuses, for example "ntp_servers". Core then plans the
	// other settings without it. Empty means all settings of the call. PlanPorts and PlanWireless leave it empty: core
	// plans no port change of the push. To refuse one port change only, put it in the plan and refuse it in ApplyPorts.
	Setting string
	// Reason is for the admin. It must not contain credentials.
	Reason string
}

func (e *RefusedError) Error() string {
	s := "refused"
	if e.Setting != "" {
		s += " " + e.Setting
	}
	if e.Reason != "" {
		s += ": " + e.Reason
	}
	return s
}

// Refused reports whether err of a Plan method is permanent, and returns the refusal. An error that matches
// errors.ErrUnsupported refuses all settings of the call, but not one of the operating system (for example EOPNOTSUPP
// of a socket): the driver did not decide that. A timeout or a canceled call is never a refusal.
func Refused(err error) (*RefusedError, bool) {
	if err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, false
	}
	var (
		r     *RefusedError
		errno syscall.Errno
	)
	switch {
	case errors.As(err, &r):
		if r.Reason == "" {
			return &RefusedError{Setting: r.Setting, Reason: "refused by the driver"}, true
		}
		return r, true
	case errors.Is(err, errors.ErrUnsupported) && !errors.As(err, &errno):
		return &RefusedError{Reason: err.Error()}, true
	}
	return nil, false
}
