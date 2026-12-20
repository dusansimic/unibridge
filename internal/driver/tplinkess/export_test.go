// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"

	"github.com/davidlukac/escp-go/model"
)

// WriteDirectForTest sends one SetPort straight to the ESCP client, to test the library gate.
func (t *Target) WriteDirectForTest(ctx context.Context, cfg model.PortConfig) error {
	return t.c.SetPort(ctx, cfg)
}
