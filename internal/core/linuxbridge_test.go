// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/linuxbridge"
	"github.com/dusansimic/unibridge/internal/driver/linuxbridge/netnstest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

type bridgeTarget interface {
	driver.Target
	driver.SwitchFacet
	driver.SystemFacet
}

// bridgeDevice is a bridge of the test namespace behind the linux-bridge driver.
type bridgeDevice struct {
	bridgeTarget
	t       *testing.T
	applies atomic.Int32
}

func (d *bridgeDevice) read() (*modelv1.SwitchConfig, error) {
	snap, err := d.CollectPorts(context.Background(), 1)
	return snap.GetConfig(), err
}

// Config returns the settings that the kernel has now.
func (d *bridgeDevice) Config() *modelv1.SwitchConfig {
	d.t.Helper()
	cfg, err := d.read()
	if err != nil {
		d.t.Fatal(err)
	}
	return cfg
}

// Applies returns the number of Apply calls that changed the bridge.
func (d *bridgeDevice) Applies() int { return int(d.applies.Load()) }

func (d *bridgeDevice) ApplyPorts(ctx context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	before, err := d.read()
	if err != nil {
		return nil, err
	}
	res, err := d.bridgeTarget.ApplyPorts(ctx, unit, plan)
	if after, rerr := d.read(); rerr == nil && !proto.Equal(before, after) {
		d.applies.Add(1)
	}
	return res, err
}

// newBridgeHarness is newRemoteHarness with a real bridge of 8 ports. Call it only in netnstest.Run.
func newBridgeHarness(t *testing.T) *harness {
	t.Helper()
	netnstest.Bridge(t, 8) // first: the fake controller needs lo
	ports := make([]string, 8)
	for i := range ports {
		ports[i] = fmt.Sprintf("p%d", i+1)
	}
	tg, err := linuxbridge.Open(t.Context(), driver.TargetConfig{
		Name: "lab", Driver: linuxbridge.Name, Address: "br0", ProtectedPorts: []int32{1},
		Options: map[string]string{"ports": strings.Join(ports, ","), "mgmt_interface": "br0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	h := newHarness(t)
	h.useSidecar(serveSidecar(t, &bridgeDevice{bridgeTarget: tg.(bridgeTarget), t: t}))
	return h
}
