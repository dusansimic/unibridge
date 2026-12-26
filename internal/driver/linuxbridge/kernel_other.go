// SPDX-License-Identifier: BSD-2-Clause

//go:build !linux

package linuxbridge

import "errors"

func newKernel() (kernel, error) {
	return nil, errors.New("this driver needs Linux")
}
