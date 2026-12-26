// SPDX-License-Identifier: BSD-2-Clause

package mikrotiktest

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The menus of the fake.
const (
	menuInterface = "interface"
	menuEthernet  = "interface/ethernet"
	menuBridge    = "interface/bridge"
	menuPort      = "interface/bridge/port"
	menuRow       = "interface/bridge/vlan"
	menuVLANIf    = "interface/vlan"
	menuBond      = "interface/bonding"
	menuList      = "interface/list"
	menuMember    = "interface/list/member"
	menuAddress   = "ip/address"
	menuAddress6  = "ipv6/address"
	menuLoopback  = "lo" // not a REST menu
)

// properties are the names that PUT and PATCH accept, and the ones that PUT needs.
var properties = map[string]struct{ required, optional []string }{
	menuEthernet: {nil, []string{"name", "disabled"}},
	menuBridge: {[]string{"name"}, []string{
		"vlan-filtering", "ether-type", "frame-types", "ingress-filtering", "pvid", "mvrp", "disabled",
	}},
	menuPort:     {[]string{"interface", "bridge"}, []string{"pvid", "frame-types", "ingress-filtering", "tag-stacking", "disabled"}},
	menuRow:      {[]string{"bridge", "vlan-ids"}, []string{"tagged", "untagged", "disabled"}},
	menuVLANIf:   {[]string{"name", "interface", "vlan-id"}, []string{"disabled", "use-service-tag"}},
	menuBond:     {[]string{"name", "slaves"}, []string{"disabled"}},
	menuList:     {[]string{"name"}, nil},
	menuMember:   {[]string{"list", "interface"}, []string{"disabled"}},
	menuAddress:  {[]string{"address", "interface"}, []string{"disabled"}},
	menuAddress6: {[]string{"address", "interface"}, []string{"disabled"}},
}

var defaults = map[string]record{
	menuBridge: {
		"vlan-filtering": "false", "ether-type": "0x8100", "frame-types": "admit-all", "ingress-filtering": "true",
		"pvid": "1", "mvrp": "false", "disabled": "false", "dynamic": "false",
	},
	menuPort: {
		"pvid": "1", "frame-types": "admit-all", "ingress-filtering": "true", "tag-stacking": "false",
		"disabled": "false", "dynamic": "false",
	},
	menuRow:      {"tagged": "", "untagged": "", "disabled": "false", "dynamic": "false"},
	menuVLANIf:   {"disabled": "false"},
	menuBond:     {"disabled": "false"},
	menuMember:   {"disabled": "false"},
	menuAddress:  {"disabled": "false", "invalid": "false", "dynamic": "false"},
	menuAddress6: {"disabled": "false", "invalid": "false", "dynamic": "false"},
}

func knownMenu(menu string) bool {
	_, ok := properties[menu]
	return ok || menu == menuInterface
}

func (d *Device) insert(menu string, r record) record {
	d.nextID++
	r[".id"] = fmt.Sprintf("*%X", d.nextID)
	d.tables[menu] = append(d.tables[menu], r)
	return r
}

func (d *Device) find(menu, id string) (int, record) {
	for i, r := range d.tables[menu] {
		if r[".id"] == id {
			return i, r
		}
	}
	return -1, nil
}

// iface returns the record of the interface with this name.
func (d *Device) iface(name string) record {
	for _, menu := range []string{menuEthernet, menuBridge, menuVLANIf, menuBond, menuLoopback} {
		for _, r := range d.tables[menu] {
			if r["name"] == name {
				return r
			}
		}
	}
	return nil
}

func (d *Device) has(menu, name string) bool {
	return slices.ContainsFunc(d.tables[menu], func(r record) bool { return r["name"] == name })
}

func (d *Device) add(menu string, body map[string]string) (int, any) {
	p := properties[menu]
	if p.required == nil {
		return fail(400, "no such command")
	}
	for _, k := range p.required {
		if body[k] == "" {
			return fail(400, "missing value of "+k)
		}
	}
	r := record{}
	maps.Copy(r, defaults[menu])
	if detail := d.merge(menu, r, body); detail != "" {
		return fail(400, detail)
	}
	return 201, d.insert(menu, r)
}

func (d *Device) update(menu string, old record, body map[string]string) (int, any) {
	r := maps.Clone(old)
	if detail := d.merge(menu, r, body); detail != "" {
		return fail(400, detail)
	}
	oldName := old["name"]
	maps.Copy(old, r)
	if oldName != "" && r["name"] != oldName && menu != menuList {
		d.rename(oldName, r["name"])
	}
	return 200, old
}

// merge puts body into r and checks the result. It returns the detail of the error, or "".
func (d *Device) merge(menu string, r record, body map[string]string) string {
	p := properties[menu]
	for k, v := range body {
		if k != "comment" && !slices.Contains(p.required, k) && !slices.Contains(p.optional, k) {
			return "unknown parameter " + k
		}
		switch v {
		case "yes":
			v = "true"
		case "no":
			v = "false"
		}
		if (k == "disabled" || k == "vlan-filtering" || k == "ingress-filtering" || k == "tag-stacking" || k == "mvrp") &&
			v != "true" && v != "false" {
			return "invalid value of " + k
		}
		if k == "pvid" || k == "vlan-id" {
			if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 4094 {
				return "value of " + k + " out of range (1..4094)"
			}
		}
		if k == "frame-types" && v != "admit-all" && v != "admit-only-vlan-tagged" && v != "admit-only-untagged-and-priority-tagged" {
			return "input does not match any value of frame-types"
		}
		r[k] = v
	}
	if name, ok := body["name"]; ok && menu != menuList {
		if o := d.iface(name); o != nil && o[".id"] != r[".id"] {
			return "failure: already have interface with such name"
		}
	}
	switch menu {
	case menuPort:
		if !d.has(menuBridge, r["bridge"]) {
			return "input does not match any value of bridge"
		}
		if (d.iface(r["interface"]) == nil || d.has(menuBridge, r["interface"])) && !d.has(menuList, r["interface"]) {
			return "input does not match any value of interface"
		}
		for _, o := range d.tables[menuPort] {
			if o[".id"] != r[".id"] && o["interface"] == r["interface"] {
				return "failure: device already added as bridge port"
			}
		}
	case menuRow:
		return d.checkRow(r)
	case menuVLANIf, menuAddress, menuAddress6, menuMember:
		if d.iface(r["interface"]) == nil {
			return "input does not match any value of interface"
		}
		if menu == menuMember && !d.has(menuList, r["list"]) {
			return "input does not match any value of list"
		}
	case menuBond:
		for _, s := range split(r["slaves"]) {
			if !d.has(menuEthernet, s) {
				return "input does not match any value of slaves"
			}
		}
	}
	return ""
}

func (d *Device) checkRow(r record) string {
	if !d.has(menuBridge, r["bridge"]) {
		return "input does not match any value of bridge"
	}
	ids, err := parseIDs(r["vlan-ids"])
	if err != nil {
		return "invalid value of vlan-ids"
	}
	for _, list := range []string{"tagged", "untagged"} {
		for _, n := range split(r[list]) {
			if d.iface(n) == nil && !d.has(menuList, n) {
				return "input does not match any value of " + list
			}
		}
	}
	untagged := split(r["untagged"])
	if slices.ContainsFunc(split(r["tagged"]), func(n string) bool { return slices.Contains(untagged, n) }) {
		return "failure: interface cannot be in tagged and untagged at the same time"
	}
	for _, o := range d.tables[menuRow] {
		if o[".id"] == r[".id"] || o["bridge"] != r["bridge"] {
			continue
		}
		other, _ := parseIDs(o["vlan-ids"])
		if slices.ContainsFunc(ids, func(v int) bool { return slices.Contains(other, v) }) {
			return "failure: vlan already added"
		}
	}
	return ""
}

func (d *Device) remove(menu string, i int) (int, any) {
	if menu == menuEthernet {
		return fail(400, "no such command")
	}
	name := d.tables[menu][i]["name"]
	d.tables[menu] = slices.Delete(d.tables[menu], i, i+1)
	if menu == menuBridge {
		ofBridge := func(r record) bool { return r["bridge"] == name }
		d.tables[menuPort] = slices.DeleteFunc(d.tables[menuPort], ofBridge)
		d.tables[menuRow] = slices.DeleteFunc(d.tables[menuRow], ofBridge)
	}
	return 204, nil
}

// rename changes the references to an interface, as RouterOS does.
func (d *Device) rename(from, to string) {
	for menu, rs := range d.tables {
		for _, r := range rs {
			keys := []string{"interface", "bridge", "tagged", "untagged", "slaves"}
			if menu == menuList || menu == menuLoopback {
				continue
			}
			for _, k := range keys {
				if _, ok := r[k]; !ok {
					continue
				}
				names := split(r[k])
				for i, n := range names {
					if n == from {
						names[i] = to
					}
				}
				r[k] = strings.Join(names, ",")
			}
		}
	}
}

// ports lists the static bridge ports and the dynamic ports of interface lists.
func (d *Device) ports() []record {
	var out []record
	for _, p := range d.tables[menuPort] {
		c := maps.Clone(p)
		out = append(out, c)
		if !d.has(menuList, p["interface"]) {
			continue
		}
		for _, m := range d.tables[menuMember] {
			if m["list"] != p["interface"] {
				continue
			}
			dyn := maps.Clone(p)
			dyn[".id"], dyn["interface"], dyn["dynamic"] = "*D"+strings.TrimPrefix(m[".id"], "*"), m["interface"], "true"
			out = append(out, dyn)
		}
	}
	for _, p := range out {
		i := d.iface(p["interface"])
		p["inactive"] = strconv.FormatBool(i == nil || !d.running(i))
	}
	return out
}

func (d *Device) slave(name string) bool {
	return slices.ContainsFunc(d.ports(), func(p record) bool { return p["interface"] == name }) ||
		slices.ContainsFunc(d.tables[menuBond], func(b record) bool { return slices.Contains(split(b["slaves"]), name) })
}

// list returns the records of a menu as GET shows them.
func (d *Device) list(menu string) []record {
	switch menu {
	case menuInterface:
		var out []record
		for _, t := range []struct{ menu, typ string }{
			{menuEthernet, "ether"}, {menuBridge, "bridge"}, {menuVLANIf, "vlan"}, {menuBond, "bond"}, {menuLoopback, "loopback"},
		} {
			for _, r := range d.tables[t.menu] {
				o := record{
					".id": r[".id"], "name": r["name"], "type": t.typ, "disabled": r["disabled"],
					"running": strconv.FormatBool(d.running(r)), "mac-address": r["mac-address"],
				}
				if v := r["default-name"]; v != "" {
					o["default-name"] = v
				}
				if d.slave(r["name"]) {
					o["slave"] = "true"
				}
				for _, k := range []string{"rx-byte", "tx-byte", "rx-packet", "tx-packet", "rx-error", "tx-error"} {
					o[k] = "0"
					if v := r[k]; v != "" {
						o[k] = v
					}
				}
				out = append(out, o)
			}
		}
		return out
	case menuEthernet:
		var out []record
		for _, r := range d.tables[menu] {
			o := maps.Clone(r)
			maps.DeleteFunc(o, func(k, _ string) bool { return strings.HasPrefix(k, "_") })
			o["running"] = strconv.FormatBool(d.running(r))
			if d.slave(r["name"]) {
				o["slave"] = "true"
			}
			out = append(out, o)
		}
		return out
	case menuBridge:
		var out []record
		for _, r := range d.tables[menu] {
			o := maps.Clone(r)
			if o["vlan-filtering"] != "true" {
				for _, k := range []string{"ether-type", "frame-types", "ingress-filtering", "pvid", "mvrp"} {
					delete(o, k)
				}
			}
			out = append(out, o)
		}
		return out
	case menuPort:
		return d.ports()
	case menuRow:
		var out []record
		for _, r := range d.tables[menu] {
			out = append(out, maps.Clone(r))
		}
		return append(out, d.dynamicRows()...)
	case menuAddress, menuAddress6:
		var out []record
		for _, r := range d.tables[menu] {
			o := maps.Clone(r)
			o["actual-interface"] = o["interface"]
			for _, p := range d.ports() {
				if p["interface"] == o["interface"] {
					o["actual-interface"] = p["bridge"]
				}
			}
			out = append(out, o)
		}
		return out
	default:
		var out []record
		for _, r := range d.tables[menu] {
			out = append(out, maps.Clone(r))
		}
		return out
	}
}

// dynamicRows computes the VLAN entries that RouterOS adds for the PVIDs in use and for the VLAN interfaces of a
// bridge with VLAN filtering.
func (d *Device) dynamicRows() []record {
	var out []record
	add := func(bridge string, vlan int, tagged, untagged, comment string) {
		out = append(out, record{
			".id": fmt.Sprintf("*F%X", len(out)+1), "bridge": bridge, "vlan-ids": strconv.Itoa(vlan),
			"tagged": tagged, "untagged": untagged, "disabled": "false", "dynamic": "true", "comment": comment,
		})
	}
	for _, b := range d.tables[menuBridge] {
		if b["vlan-filtering"] != "true" {
			continue
		}
		name := b["name"]
		// static reports whether a static entry of the VLAN lists the interface.
		static := func(vlan int, iface string) bool {
			for _, r := range d.tables[menuRow] {
				ids, _ := parseIDs(r["vlan-ids"])
				if r["bridge"] == name && r["disabled"] != "true" && slices.Contains(ids, vlan) &&
					(slices.Contains(split(r["tagged"]), iface) || slices.Contains(split(r["untagged"]), iface)) {
					return true
				}
			}
			return false
		}
		untagged := map[int][]string{}
		use := func(iface, pvid, frameTypes string, running bool) {
			v, err := strconv.Atoi(pvid)
			if err != nil || frameTypes == "admit-only-vlan-tagged" {
				return
			}
			if _, ok := untagged[v]; !ok {
				untagged[v] = nil // the PVID has an entry also without a running port
			}
			if running && !static(v, iface) {
				untagged[v] = append(untagged[v], iface)
			}
		}
		use(name, b["pvid"], b["frame-types"], d.running(b))
		for _, p := range d.ports() {
			if p["bridge"] == name && !d.has(menuList, p["interface"]) {
				i := d.iface(p["interface"])
				use(p["interface"], p["pvid"], p["frame-types"], p["disabled"] != "true" && i != nil && d.running(i))
			}
		}
		for _, v := range slices.Sorted(maps.Keys(untagged)) {
			add(name, v, "", strings.Join(untagged[v], ","), "added by pvid")
		}
		for _, i := range d.tables[menuVLANIf] {
			v, _ := strconv.Atoi(i["vlan-id"])
			if i["interface"] == name && i["disabled"] != "true" && !static(v, name) {
				add(name, v, name, "", "added by vlan on bridge")
			}
		}
	}
	return out
}
