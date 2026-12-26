// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// The REST menus the driver uses.
const (
	menuInterface = "interface"
	menuEthernet  = "interface/ethernet"
	menuBridge    = "interface/bridge"
	menuPort      = "interface/bridge/port"
	menuRow       = "interface/bridge/vlan"
	menuVLANIf    = "interface/vlan"
)

const (
	admitAll      = "admit-all"
	admitTagged   = "admit-only-vlan-tagged"
	admitUntagged = "admit-only-untagged-and-priority-tagged"
)

const (
	defaultVLAN = 1
	maxVLAN     = 4094
	// maxDynamicVLANs limits the VLAN IDs of all dynamic entries together. A short text like "1-4094" is many IDs.
	maxDynamicVLANs = 1 << 20
)

type ifaceRecord struct {
	ID          string `json:".id"`
	Name        string `json:"name"`
	DefaultName string `json:"default-name"`
	Type        string `json:"type"`
	Running     string `json:"running"`
	Disabled    string `json:"disabled"`
	RxByte      string `json:"rx-byte"`
	TxByte      string `json:"tx-byte"`
	RxPacket    string `json:"rx-packet"`
	TxPacket    string `json:"tx-packet"`
	RxError     string `json:"rx-error"`
	TxError     string `json:"tx-error"`
	MAC         string `json:"mac-address"`
}

const ifaceProperties = "name,default-name,type,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,mac-address"

// hwName is the stable name of an interface. Only ethernet interfaces have a default name.
func (i ifaceRecord) hwName() string { return cmp.Or(i.DefaultName, i.Name) }

type bridgeRecord struct {
	Name             string `json:"name"`
	VLANFiltering    string `json:"vlan-filtering"`
	EtherType        string `json:"ether-type"`
	FrameTypes       string `json:"frame-types"`
	IngressFiltering string `json:"ingress-filtering"`
	PVID             string `json:"pvid"`
	MVRP             string `json:"mvrp"`
	Disabled         string `json:"disabled"`
	Dynamic          string `json:"dynamic"`
	Managed          string `json:"managed"`
}

const bridgeProperties = "name,vlan-filtering,ether-type,frame-types,ingress-filtering,pvid,mvrp,disabled,dynamic,managed"

type portRecord struct {
	ID               string `json:".id"`
	Interface        string `json:"interface"`
	Bridge           string `json:"bridge"`
	PVID             string `json:"pvid"`
	FrameTypes       string `json:"frame-types"`
	IngressFiltering string `json:"ingress-filtering"`
	TagStacking      string `json:"tag-stacking"`
	Disabled         string `json:"disabled"`
	Dynamic          string `json:"dynamic"`
	Managed          string `json:"managed"`
}

const portProperties = "interface,bridge,pvid,frame-types,ingress-filtering,tag-stacking,disabled,dynamic,managed"

type rowRecord struct {
	ID       string `json:".id"`
	Bridge   string `json:"bridge"`
	VLANIDs  string `json:"vlan-ids"`
	Tagged   string `json:"tagged"`
	Untagged string `json:"untagged"`
	Dynamic  string `json:"dynamic"`
	Disabled string `json:"disabled"`
	Comment  string `json:"comment"`
}

const rowProperties = "bridge,vlan-ids,tagged,untagged,dynamic,disabled,comment"

type vlanIfRecord struct {
	Name      string `json:"name"`
	Interface string `json:"interface"`
	VLANID    string `json:"vlan-id"`
	Service   string `json:"use-service-tag"`
}

const vlanIfProperties = "name,interface,vlan-id,use-service-tag"

// member is a port of the bridge, or the bridge interface itself.
type member struct {
	id         string // of the bridge port, empty for the bridge itself
	pvid       int
	frameTypes string
	ingress    bool
}

// devicePort is one port of the switch.
type devicePort struct {
	ifaceRecord
	bridge *member // nil when the interface is not a port of the bridge
}

// vlanEntry is one entry of the bridge VLAN table. A static entry has one VLAN.
type vlanEntry struct {
	id               string
	vlans            []int
	tagged, untagged []string
	comment          string
}

// state is one reading of everything the driver manages.
type state struct {
	bridge  string
	self    member                 // the bridge interface
	ifaces  map[string]ifaceRecord // by name
	ports   []devicePort           // port 1 first
	bridged map[string]*member     // all ports of the bridge, by interface name
	static  map[int]*vlanEntry     // by VLAN
	dynamic []vlanEntry
	vlanIfs map[string]int // VLAN interfaces on the bridge, name to VLAN
	// service has the VLAN interfaces with an 802.1ad tag. The bridge handles their frames as untagged.
	service map[string]bool
}

type vlanSet map[int]bool

func (s vlanSet) sorted() []int32 {
	var out []int32
	for _, v := range slices.Sorted(maps.Keys(s)) {
		if s[v] {
			out = append(out, int32(v))
		}
	}
	return out
}

func setOf(ids []int32) vlanSet {
	s := vlanSet{}
	for _, id := range ids {
		s[int(id)] = true
	}
	return s
}

// read reads the device with 5 requests and checks the layout.
func (t *Target) read(ctx context.Context) (*state, error) {
	var (
		ifs     []ifaceRecord
		bridges []bridgeRecord
		ports   []portRecord
		rows    []rowRecord
		vlanIfs []vlanIfRecord
	)
	for _, r := range []struct {
		menu, properties string
		out              any
	}{
		{menuInterface, ifaceProperties, &ifs},
		{menuBridge, bridgeProperties, &bridges},
		{menuPort, portProperties, &ports},
		{menuRow, rowProperties, &rows},
		{menuVLANIf, vlanIfProperties, &vlanIfs},
	} {
		if err := t.c.get(ctx, r.menu, r.properties, r.out); err != nil {
			return nil, err
		}
	}

	found, err := t.findPorts(ifs)
	if err != nil {
		return nil, err
	}
	br, err := t.checkBridge(bridges)
	if err != nil {
		return nil, err
	}
	st := &state{
		bridge: br.Name, ifaces: map[string]ifaceRecord{}, bridged: map[string]*member{},
		static: map[int]*vlanEntry{}, vlanIfs: map[string]int{}, service: map[string]bool{},
		self: member{pvid: atoi(br.PVID), frameTypes: br.FrameTypes, ingress: br.IngressFiltering == "true"},
	}
	for _, i := range ifs {
		// In a list of names, "a,b" looks like two interfaces. So no interface can have such a name.
		if strings.Contains(i.Name, ",") {
			return nil, fmt.Errorf("the interface name %q has a comma, rename it", i.Name)
		}
		st.ifaces[i.Name] = i
	}
	for _, i := range found {
		st.ports = append(st.ports, devicePort{ifaceRecord: i})
	}
	if err := t.addBridgePorts(st, ports); err != nil {
		return nil, err
	}
	if err := st.addRows(rows); err != nil {
		return nil, err
	}
	for _, v := range vlanIfs {
		if v.Interface == st.bridge {
			st.vlanIfs[v.Name], st.service[v.Name] = atoi(v.VLANID), v.Service == "true"
		}
	}
	return st, nil
}

// checkBridge finds the bridge and checks that the driver can manage it. It never repairs a setting.
func (t *Target) checkBridge(bridges []bridgeRecord) (bridgeRecord, error) {
	var br bridgeRecord
	var names []string
	for _, b := range bridges {
		names = append(names, b.Name)
		if b.Name == t.bridge || t.bridge == "" {
			br = b
		}
	}
	list := strings.Join(names, ", ")
	switch {
	case t.bridge == "" && len(bridges) == 0:
		return br, errors.New("the device has no bridge, see docs/drivers/mikrotik.md")
	case t.bridge == "" && len(bridges) > 1:
		return br, fmt.Errorf("the device has more than one bridge (%s), set the option \"bridge\"", list)
	case br.Name == "":
		return br, fmt.Errorf("the device has no bridge %q (bridges: %s)", t.bridge, cmp.Or(list, "none"))
	case br.Disabled == "true":
		return br, fmt.Errorf("bridge %q is disabled, enable it", br.Name)
	case br.Dynamic == "true" || br.Managed == "true":
		return br, fmt.Errorf("bridge %q is dynamic or managed by another service, the driver cannot manage it", br.Name)
	case br.VLANFiltering != "true":
		return br, fmt.Errorf("bridge %q has vlan-filtering off: turn it on yourself, see docs/drivers/mikrotik.md. "+
			"The driver never does it", br.Name)
	case br.EtherType != "0x8100":
		return br, fmt.Errorf("bridge %q has ether-type %q, only 0x8100 is supported", br.Name, br.EtherType)
	case br.MVRP == "true":
		return br, fmt.Errorf("bridge %q has mvrp on, turn it off: it changes the VLAN table by itself", br.Name)
	case atoi(br.PVID) == 0 || !validFrameTypes(br.FrameTypes):
		return br, fmt.Errorf("bridge %q reports no valid pvid and frame-types", br.Name)
	}
	return br, checkName(br.Name)
}

// reSafeName matches the names that RouterOS takes as they are in a list of names. Other names can mean another
// interface there, for example a protected port: RouterOS reads "*3" as an ID, and a quote or a "{" in a name can start
// a new item. The VM tests write each pair of the special characters below.
var reSafeName = regexp.MustCompile(`^[A-Za-z0-9_<][A-Za-z0-9 _.:/+()<>@#=~-]*$`)

// checkName refuses an interface name that the driver cannot write to the VLAN table safely.
func checkName(name string) error {
	if !reSafeName.MatchString(name) {
		return fmt.Errorf("the interface name %q is not safe, RouterOS can read it as another interface: rename it, "+
			"use letters (A to Z), digits and - _ . / only", name)
	}
	return nil
}

// addBridgePorts reads the ports of the bridge and checks the device ports.
func (t *Target) addBridgePorts(st *state, ports []portRecord) error {
	static := map[string]portRecord{}
	for _, p := range ports {
		if p.Bridge != st.bridge {
			continue
		}
		if _, ok := st.ifaces[p.Interface]; !ok {
			return fmt.Errorf("bridge %q has the interface list %q as a port: add each interface as a port", st.bridge, p.Interface)
		}
		if err := checkName(p.Interface); err != nil {
			return err
		}
		st.bridged[p.Interface] = &member{
			id: p.ID, pvid: cmp.Or(atoi(p.PVID), defaultVLAN), frameTypes: cmp.Or(p.FrameTypes, admitAll),
			ingress: p.IngressFiltering == "true",
		}
		static[p.Interface] = p
	}
	for i := range st.ports {
		dp := &st.ports[i]
		p, in := static[dp.Name]
		if err := checkName(dp.Name); err != nil {
			return fmt.Errorf("port %d: %w", i+1, err)
		}
		if !t.protected[int32(i+1)] && (!in || p.Disabled == "true" || p.Dynamic == "true" || p.Managed == "true") {
			return fmt.Errorf("port %d (%s) is not an enabled static port of bridge %q: add it to the bridge, "+
				"list it in the protected ports, or leave it out with the option \"ports\"", i+1, dp.Name, st.bridge)
		}
		if !in {
			continue
		}
		if p.TagStacking == "true" {
			return fmt.Errorf("port %d (%s) has tag-stacking on, turn it off", i+1, dp.Name)
		}
		if atoi(p.PVID) == 0 || !validFrameTypes(p.FrameTypes) || (p.IngressFiltering != "true" && p.IngressFiltering != "false") {
			return fmt.Errorf("port %d (%s) reports no valid pvid, frame-types and ingress-filtering", i+1, dp.Name)
		}
		dp.bridge = st.bridged[dp.Name]
	}
	return nil
}

// addRows reads the VLAN table entries of the bridge.
func (st *state) addRows(rows []rowRecord) error {
	dynamicVLANs := 0
	for _, r := range rows {
		if r.Bridge != st.bridge {
			continue
		}
		e := vlanEntry{id: r.ID, tagged: splitList(r.Tagged), untagged: splitList(r.Untagged), comment: r.Comment}
		if r.Dynamic == "true" {
			ids, err := parseVLANs(r.VLANIDs)
			if err != nil {
				return err
			}
			if dynamicVLANs += len(ids); dynamicVLANs > maxDynamicVLANs {
				return fmt.Errorf("the dynamic VLAN table entries of the device have more than %d VLAN IDs", maxDynamicVLANs)
			}
			e.vlans = ids
			st.dynamic = append(st.dynamic, e)
			continue
		}
		v := atoi(r.VLANIDs)
		switch {
		case v < 1 || v > maxVLAN:
			return fmt.Errorf("VLAN table entry %.100q has more than one VLAN ID: split it, one entry for each VLAN", r.VLANIDs)
		case r.Disabled == "true":
			return fmt.Errorf("the VLAN table entry of VLAN %d is disabled, enable it or remove it", v)
		case st.static[v] != nil:
			return fmt.Errorf("VLAN %d has two static VLAN table entries, remove one", v)
		}
		for _, n := range slices.Concat(e.tagged, e.untagged) {
			if _, ok := st.ifaces[n]; !ok {
				return fmt.Errorf("the VLAN table entry of VLAN %d names the interface list %q: list each interface", v, n)
			}
			if err := checkName(n); err != nil {
				return err
			}
		}
		e.vlans = []int{v}
		st.static[v] = &e
	}
	return nil
}

var reNameParts = regexp.MustCompile(`\d+|\D+`)

// naturalCompare puts ether2 before ether10.
func naturalCompare(a, b string) int {
	x, y := reNameParts.FindAllString(a, -1), reNameParts.FindAllString(b, -1)
	for i := range min(len(x), len(y)) {
		n, nerr := strconv.Atoi(x[i])
		m, merr := strconv.Atoi(y[i])
		c := strings.Compare(x[i], y[i])
		if nerr == nil && merr == nil {
			c = cmp.Compare(n, m)
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(x), len(y))
}

// etherInterfaces returns the ethernet interfaces in default order.
func etherInterfaces(ifs []ifaceRecord) []ifaceRecord {
	out := slices.DeleteFunc(slices.Clone(ifs), func(i ifaceRecord) bool { return i.Type != "ether" })
	slices.SortFunc(out, func(a, b ifaceRecord) int { return naturalCompare(a.hwName(), b.hwName()) })
	return out
}

// findPorts finds the interfaces of the ports again. The port list is fixed at Open and does not depend on the
// bridge, so a port number always means the same interface.
func (t *Target) findPorts(ifs []ifaceRecord) ([]ifaceRecord, error) {
	ethers := etherInterfaces(ifs)
	changed := func(why string) error {
		return fmt.Errorf("the ethernet interfaces changed, restart unibridge to read them again (%s)", why)
	}
	if !t.byName && len(ethers) != len(t.keys) {
		return nil, changed(fmt.Sprintf("%d interfaces, %d at the start", len(ethers), len(t.keys)))
	}
	out := make([]ifaceRecord, len(t.keys))
	for n, key := range t.keys {
		i := slices.IndexFunc(ethers, func(e ifaceRecord) bool {
			if t.byName {
				return e.Name == key
			}
			return e.hwName() == key
		})
		if i < 0 {
			return nil, changed(fmt.Sprintf("no ethernet interface %q", key))
		}
		out[n] = ethers[i]
	}
	return out, nil
}

// membership is the effective VLAN membership of a bridge port or of the bridge interface. It does not use
// current-tagged and current-untagged: they list running ports only.
func (st *state) membership(name string) (tagged, untagged vlanSet) {
	tagged, untagged = st.configured(name)
	m := st.memberOf(name)
	for _, e := range st.dynamic {
		// The lists are searched once for each entry, not once for each VLAN of a range.
		isTagged, isUntagged := slices.Contains(e.tagged, name), slices.Contains(e.untagged, name)
		if !isTagged && !isUntagged {
			continue
		}
		for _, v := range e.vlans {
			if isTagged {
				tagged[v] = true
			}
			if isUntagged && (m == nil || v != m.pvid) {
				untagged[v] = true
			}
		}
	}
	return tagged, untagged
}

// configured is the membership from the static entries and from the PVID.
func (st *state) configured(name string) (tagged, untagged vlanSet) {
	tagged, untagged = vlanSet{}, vlanSet{}
	for v, e := range st.static {
		if slices.Contains(e.tagged, name) {
			tagged[v] = true
		}
		if slices.Contains(e.untagged, name) {
			untagged[v] = true
		}
	}
	// A static tagged entry wins over the PVID.
	if m := st.memberOf(name); m != nil && m.frameTypes != admitTagged && !tagged[m.pvid] {
		untagged[m.pvid] = true
	}
	return tagged, untagged
}

func (st *state) memberOf(name string) *member {
	if name == st.bridge {
		return &st.self
	}
	return st.bridged[name]
}

// ownVLANs are the VLANs of the device itself: of the bridge interface and of the VLAN interfaces on it.
func (st *state) ownVLANs() vlanSet {
	own, untagged := st.membership(st.bridge)
	maps.Copy(own, untagged)
	for _, v := range st.vlanIfs {
		own[v] = true
	}
	return own
}

// vlans are all VLANs that exist on the bridge now.
func (st *state) vlans() vlanSet {
	all := st.ownVLANs()
	all[defaultVLAN] = true
	for v := range st.static {
		all[v] = true
	}
	for _, e := range st.dynamic {
		for _, v := range e.vlans {
			all[v] = true
		}
	}
	return all
}

// config converts the reading to the neutral model, in device port indices.
func (st *state) config() *modelv1.SwitchConfig {
	cfg := &modelv1.SwitchConfig{}
	for _, v := range st.vlans().sorted() {
		vlan := &modelv1.Vlan{Id: v}
		if e := st.static[int(v)]; e != nil {
			vlan.Name = e.comment
		}
		cfg.Vlans = append(cfg.Vlans, vlan)
	}
	for i, p := range st.ports {
		en := p.Disabled != "true"
		pc := &modelv1.PortConfig{Index: int32(i + 1), Enabled: &en}
		if p.bridge != nil {
			tagged, untagged := st.membership(p.Name)
			pc.Tagged, pc.Untagged = tagged.sorted(), untagged.sorted()
			if len(tagged)+len(untagged) > 0 {
				pvid := int32(p.bridge.pvid)
				pc.Pvid = &pvid
			} else {
				// RouterOS still has a PVID, but no frame gets it. Without ingress filtering, tagged frames come in.
				pc.NoVlan = p.bridge.ingress
			}
		}
		cfg.Ports = append(cfg.Ports, pc)
	}
	return cfg
}

func validFrameTypes(f string) bool { return f == admitAll || f == admitTagged || f == admitUntagged }

// atoi returns 0 for a text that is not a number.
func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// parseVLANs reads "10" or "100-103,110". The result is sorted and has each VLAN once. A hostile text costs little:
// the number of parts has a limit, and overlapping ranges are expanded once.
func parseVLANs(s string) ([]int, error) {
	bad := func() ([]int, error) {
		return nil, fmt.Errorf("the device reports the VLAN IDs %.100q, that is not readable", s)
	}
	if strings.Count(s, ",") >= maxVLAN {
		return bad()
	}
	var ranges [][2]int
	for part := range strings.SplitSeq(s, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		if !isRange {
			hi = lo
		}
		a, b := atoi(lo), atoi(hi)
		if a < 1 || b > maxVLAN || a > b {
			return bad()
		}
		ranges = append(ranges, [2]int{a, b})
	}
	slices.SortFunc(ranges, func(x, y [2]int) int { return x[0] - y[0] })
	var out []int
	next := 1 // the lowest VLAN that can still be new
	for _, r := range ranges {
		for v := max(r[0], next); v <= r[1]; v++ {
			out = append(out, v)
		}
		next = max(next, r[1]+1)
	}
	return out, nil
}
