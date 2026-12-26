// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"

	"github.com/davidlukac/escp-go/model"

	"github.com/dusansimic/unibridge/internal/driver"
)

// WriteDirectForTest sends one SetPort straight to the ESCP client, to test the library gate.
func (t *Target) WriteDirectForTest(ctx context.Context, cfg model.PortConfig) error {
	return t.c.SetPort(ctx, cfg)
}

// CheckConfig checks a config without a look-up of the host name.
func CheckConfig(cfg driver.TargetConfig) error {
	_, _, err := clientConfig(cfg)
	return err
}

// NewWithGateForTest is New with a gate that runs directly before each write.
func NewWithGateForTest(cfg driver.TargetConfig, gate model.WriteGate) (*Target, error) {
	return newTarget(cfg, gate)
}
