// SPDX-License-Identifier: BSD-2-Clause

// Package devctldata embeds the scenario files of the fake controller (internal/devctl).
// A scenario is the system_cfg the fake controller pushes once to each adopted device.
package devctldata

import "embed"

// FS holds the *.cfg scenario files.
//
//go:embed *.cfg
var FS embed.FS
