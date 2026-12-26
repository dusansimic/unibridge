// SPDX-License-Identifier: BSD-2-Clause

package main

// Blank imports register the built-in drivers.
import (
	_ "github.com/dusansimic/unibridge/internal/driver/linuxbridge"
	_ "github.com/dusansimic/unibridge/internal/driver/mikrotik"
	_ "github.com/dusansimic/unibridge/internal/driver/openwrt"
	_ "github.com/dusansimic/unibridge/internal/driver/remote"
	_ "github.com/dusansimic/unibridge/internal/driver/sim"
	_ "github.com/dusansimic/unibridge/internal/driver/tplinkess"
)
