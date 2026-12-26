// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"cmp"
	"context"
	"net/netip"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

type addressRecord struct {
	Address   string `json:"address"`
	Interface string `json:"interface"`
	Actual    string `json:"actual-interface"`
	Disabled  string `json:"disabled"`
	Invalid   string `json:"invalid"`
}

// Classes of an address besides the VLAN IDs.
const (
	addrOff     = 0  // not reachable through the VLANs of the bridge
	addrUnknown = -1 // the VLAN is not known
)

// classify tells through which VLAN of the bridge the address on this interface is.
func (st *state) classify(name string) int {
	if name == st.bridge {
		if st.self.frameTypes == admitTagged {
			return addrUnknown
		}
		return st.self.pvid
	}
	if v, ok := st.vlanIfs[name]; ok && !st.service[name] {
		return v
	}
	switch i := st.ifaces[name]; {
	case i.Type == "loopback", i.Type == "ether" && st.bridged[name] == nil:
		return addrOff
	}
	return addrUnknown
}

// mgmtVLAN finds the VLAN of the traffic between unibridge and the device. local and remote are the addresses of
// the connection. The result is 0 when the VLAN is not certain.
func (st *state) mgmtVLAN(rows []addressRecord, local, remote netip.Addr) int {
	type address struct {
		prefix netip.Prefix
		class  int
	}
	var own, others []address
	for _, r := range rows {
		if r.Disabled == "true" || r.Invalid == "true" {
			continue
		}
		a := address{class: st.classify(cmp.Or(r.Actual, r.Interface))}
		var err error
		if a.prefix, err = netip.ParsePrefix(r.Address); err != nil {
			a.class = addrUnknown
		}
		if a.prefix.Addr() == remote {
			own = append(own, a)
		} else {
			others = append(others, a)
		}
	}
	if len(own) == 0 || own[0].class <= addrOff {
		return 0
	}
	v := own[0].class
	direct := true
	for _, a := range own {
		if a.class != v {
			return 0
		}
		direct = direct && a.prefix.Contains(local)
	}
	for _, a := range others {
		switch {
		case a.class == v:
		case direct && a.prefix.Contains(local):
			return 0 // the host can be in the VLAN of the other address
		case !direct && a.class != addrOff:
			return 0 // the traffic is routed: it can come in through each address of the device
		}
	}
	return v
}

func (t *Target) currentMgmtVLAN(ctx context.Context) (int32, error) {
	st, err := t.read(ctx)
	if err != nil {
		return 0, err
	}
	local, remote := t.c.addrs()
	menu := "ip/address"
	if remote.Is6() {
		menu = "ipv6/address"
	}
	var rows []addressRecord
	if err := t.c.get(ctx, menu, "address,interface,actual-interface,disabled,invalid", &rows); err != nil {
		return 0, err
	}
	return int32(st.mgmtVLAN(rows, local, remote)), nil
}

// CurrentSystem reads the management VLAN. It is 0 when the driver cannot tell it for certain.
func (t *Target) CurrentSystem(ctx context.Context, unit int32) (*modelv1.SystemConfig, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	v, err := t.currentMgmtVLAN(ctx)
	if err != nil {
		return nil, t.wrap("current system", err)
	}
	return &modelv1.SystemConfig{MgmtVlan: v}, nil
}

// PlanSystem lists a change of the management VLAN. NTP, time zone and syslog are not managed.
func (t *Target) PlanSystem(ctx context.Context, unit int32, desired *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	if desired.GetMgmtVlan() == 0 {
		return &modelv1.SystemPlan{}, nil
	}
	v, err := t.currentMgmtVLAN(ctx)
	if err != nil {
		return nil, t.wrap("plan system", err)
	}
	changes := diff.System(&modelv1.SystemConfig{MgmtVlan: v}, &modelv1.SystemConfig{MgmtVlan: desired.GetMgmtVlan()})
	return &modelv1.SystemPlan{Changes: changes}, nil
}

// ApplySystem refuses every change: the driver never writes system settings.
func (t *Target) ApplySystem(_ context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	res := &modelv1.ApplyResult{}
	for i := range plan.GetChanges() {
		res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: "not supported by this driver"})
	}
	return res, nil
}
