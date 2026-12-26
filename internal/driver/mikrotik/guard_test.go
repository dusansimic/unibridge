// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"errors"
	"testing"
)

func TestGuard(t *testing.T) {
	d, cfg := bonded(t)
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "50", "untagged": "ether3"})
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "60"})
	d.Patch(menuPort, "interface", "ether1", map[string]string{"pvid": "60"})
	tg := open(t, cfg)
	st, err := tg.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	row := func(v int) string { return st.static[v].id }
	bridgePort := func(name string) string { return st.bridged[name].id }
	patch := func(menu, id string, body ...string) request {
		m := map[string]string{}
		for i := 0; i < len(body); i += 2 {
			m[body[i]] = body[i+1]
		}
		return request{method: "PATCH", menu: menu, id: id, body: m}
	}
	put := func(vlan string, body ...string) request {
		r := patch(menuRow, "", append([]string{"bridge", "bridge", "vlan-ids", vlan}, body...)...)
		r.method = "PUT"
		return r
	}
	del := func(v int) request { return request{method: "DELETE", menu: menuRow, id: row(v)} }

	for name, r := range map[string]request{
		"protected bridge port":     patch(menuPort, bridgePort("ether1"), "pvid", "10"),
		"protected ethernet":        patch(menuEthernet, st.ports[0].ID, "disabled", "true"),
		"remove protected":          patch(menuRow, row(30), "tagged", "ether2"),
		"protected tagged to untag": patch(menuRow, row(30), "tagged", "ether2", "untagged", "ether1"),
		"new entry with protected":  put("70", "tagged", "ether2,ether1"),
		"delete with protected":     del(30),
		"delete protected by PVID":  del(60),
	} {
		if err := guard(st, tg.protected, r); !errors.Is(err, ErrProtectedPort) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]request{
		"bond port":             patch(menuPort, bridgePort("bond1"), "pvid", "10"),
		"unknown port":          patch(menuPort, "*FFFF", "pvid", "10"),
		"bridge of a port":      patch(menuPort, bridgePort("ether2"), "bridge", "lan"),
		"rename ethernet":       patch(menuEthernet, st.ports[1].ID, "name", "x"),
		"ethernet of the bond":  patch(menuEthernet, "*FFFF", "disabled", "true"),
		"remove the bridge":     patch(menuRow, row(99), "tagged", "ether1"),
		"add the bridge":        patch(menuRow, row(30), "tagged", "ether1,ether2,bridge"),
		"remove the bond":       patch(menuRow, row(40), "tagged", ""),
		"unknown name":          patch(menuRow, row(50), "tagged", "wlan1"),
		"row IDs":               patch(menuRow, row(50), "vlan-ids", "51"),
		"unknown row":           patch(menuRow, "*FFFF", "tagged", "ether2"),
		"new entry with bridge": put("70", "tagged", "bridge"),
		"second entry":          put("50"),
		"several VLANs":         put("70,71"),
		"other bridge":          put("70", "bridge", "lan"),
		"delete the own VLAN":   del(99),
		"delete with the bond":  del(40),
		"bridge":                patch(menuBridge, "*1", "vlan-filtering", "false"),
		"VLAN interface":        {method: "DELETE", menu: menuVLANIf, id: "*1"},
		"address":               {method: "PUT", menu: "ip/address"},
		"method":                {method: "POST", menu: menuRow, id: row(50)},
		"ID":                    patch(menuRow, "*1/../x", "tagged", ""),
	} {
		if err := guard(st, tg.protected, r); err == nil {
			t.Errorf("%s: the guard allows it", name)
		}
	}
	for name, r := range map[string]request{
		"port":         patch(menuPort, bridgePort("ether2"), "pvid", "10", "frame-types", admitAll, "ingress-filtering", "true"),
		"ethernet":     patch(menuEthernet, st.ports[1].ID, "disabled", "true"),
		"members":      patch(menuRow, row(30), "tagged", "ether1,ether4"),
		"new entry":    put("70", "tagged", "ether2", "untagged", "ether3", "comment", "x"),
		"delete":       del(50),
		"same listing": patch(menuRow, row(40), "tagged", "bond1", "untagged", "ether2"),
	} {
		if err := guard(st, tg.protected, r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
