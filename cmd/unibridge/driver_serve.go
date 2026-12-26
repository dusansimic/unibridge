// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"

	"github.com/dusansimic/unibridge/internal/driver/serve/servecmd"
)

// cmdDriverServe serves one local driver target to a remote unibridge over ConnectRPC.
func cmdDriverServe(ctx context.Context, args []string) error {
	fs := newFlagSet("driver serve")
	run := servecmd.Serve(fs, logs.AddSecrets)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	return run(ctx)
}
