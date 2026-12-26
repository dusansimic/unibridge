// SPDX-License-Identifier: BSD-2-Clause

// Package devctldata embeds the scenario files of the fake controller (internal/devctl).
// A scenario is the system_cfg the fake controller pushes once to each adopted device: NAME.cfg, and for an access
// point NAME.ap when there is one.
package devctldata

import "embed"

// FS holds the *.cfg and *.ap scenario files.
//
//go:embed *.cfg *.ap
var FS embed.FS
