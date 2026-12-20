// SPDX-License-Identifier: BSD-2-Clause

// Package deps keeps module dependencies that later stages import, so that
// go mod tidy does not drop them. Remove each import when real code uses it.
package deps

import (
	_ "github.com/davidlukac/escp-go"
	_ "oddparts.dev/unifi-emu/catalog"
	_ "oddparts.dev/unifi-emu/inform"
)
