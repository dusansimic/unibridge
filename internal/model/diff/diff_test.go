// SPDX-License-Identifier: BSD-2-Clause

package diff

import (
	"fmt"
	"slices"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func ptr[T any](v T) *T { return &v }

const (
	kCreate = modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE
	kDelete = modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE
	kPVID   = modelv1.ChangeKind_CHANGE_KIND_PORT_PVID
	kMember = modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP
	kEnable = modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE
	kSpeed  = modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED
	kName   = modelv1.ChangeKind_CHANGE_KIND_PORT_NAME
	kMirror = modelv1.ChangeKind_CHANGE_KIND_MIRROR
	kLAG    = modelv1.ChangeKind_CHANGE_KIND_LAG
)

func vlans(ids ...int32) []*modelv1.Vlan {
	out := make([]*modelv1.Vlan, len(ids))
	for i, id := range ids {
		out[i] = &modelv1.Vlan{Id: id}
	}
	return out
}

// summary renders changes as "kind port vlan old>new tags" for comparison.
func summary(chs []*modelv1.Change) []string {
	var out []string
	for _, c := range chs {
		s := fmt.Sprintf("%s p%d v%d %q>%q", c.GetKind().String()[len("CHANGE_KIND_"):], c.GetPort(), c.GetVlan(), c.GetOldValue(), c.GetNewValue())
		if len(c.GetTags()) > 0 {
			s += fmt.Sprint(c.GetTags())
		}
		out = append(out, s)
	}
	return out
}

func TestSwitch(t *testing.T) {
	trunk := func(idx int32, untagged int32, tagged ...int32) *modelv1.PortConfig {
		return &modelv1.PortConfig{Index: idx, Untagged: []int32{untagged}, Tagged: tagged, Pvid: ptr(untagged)}
	}
	cases := []struct {
		name    string
		cur     *modelv1.SwitchConfig
		des     *modelv1.SwitchConfig
		want    []string
		wantNil bool
	}{
		{name: "nil desired", cur: &modelv1.SwitchConfig{}, des: nil, wantNil: true},
		{
			name: "equal", wantNil: true,
			cur: &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{trunk(1, 1, 10)}},
			des: &modelv1.SwitchConfig{Vlans: vlans(10, 1), Ports: []*modelv1.PortConfig{trunk(1, 1, 10)}},
		},
		{
			name: "nil current is empty",
			cur:  nil,
			des:  &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 2, Enabled: ptr(false)}}},
			want: []string{
				`VLAN_CREATE p0 v1 "">"1"`,
				`PORT_ENABLE p2 v0 "enabled">"disabled"`,
			},
		},
		{
			name: "no VLAN",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{trunk(3, 1, 10), {Index: 4, TagAll: true, Untagged: []int32{1}}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}, {Index: 4, NoVlan: true}}},
			want: []string{`PORT_MEMBERSHIP p3 v0 "U:1 T:10">"none"`, `PORT_MEMBERSHIP p4 v0 "U:1 T:*">"none"`},
		},
		{
			name: "no VLAN already", wantNil: true,
			cur: &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}, {Index: 4}}},
			des: &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}, {Index: 4, NoVlan: true}}},
		},
		{
			name: "from no VLAN",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{trunk(3, 1)}},
			want: []string{`PORT_PVID p3 v0 "">"1"`, `PORT_MEMBERSHIP p3 v0 "none">"U:1"`},
		},
		{
			name: "no VLAN and a deleted VLAN",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 3, Tagged: []int32{10}}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}}},
			want: []string{`PORT_MEMBERSHIP p3 v0 "T:10">"none"`, `VLAN_DELETE p0 v10 "10">""[vlan-in-use]`},
		},
		{
			name: "PVID and membership change",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10, 20), Ports: []*modelv1.PortConfig{trunk(3, 1, 10)}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1, 10, 20), Ports: []*modelv1.PortConfig{trunk(3, 10, 20)}},
			want: []string{
				`PORT_PVID p3 v0 "1">"10"`,
				`PORT_MEMBERSHIP p3 v0 "U:1 T:10">"U:10 T:20"`,
			},
		},
		{
			name: "untagged to tagged only",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1, 10}}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, Tagged: []int32{10}}}},
			want: []string{`PORT_MEMBERSHIP p1 v0 "U:1,10">"U:1 T:10"`},
		},
		{
			name:    "tag_all equals explicit list of the table",
			cur:     &modelv1.SwitchConfig{Vlans: vlans(1, 10, 20), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, Tagged: []int32{10, 20}}}},
			des:     &modelv1.SwitchConfig{Vlans: vlans(1, 10, 20), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, TagAll: true}}},
			wantNil: true,
		},
		{
			name: "tag_all grows with a new VLAN",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, Tagged: []int32{10}}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1, 10, 20), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, TagAll: true}}},
			want: []string{
				`VLAN_CREATE p0 v20 "">"20"`,
				`PORT_MEMBERSHIP p1 v0 "U:1 T:10">"U:1 T:*"`,
			},
		},
		{
			name: "current tag_all against explicit desired",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, TagAll: true}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{10}}}},
			want: []string{`PORT_MEMBERSHIP p1 v0 "U:1 T:*">"U:10"`},
		},
		{
			name:    "port without membership info keeps current",
			cur:     &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}}}},
			des:     &modelv1.SwitchConfig{Vlans: vlans(1), Ports: []*modelv1.PortConfig{{Index: 1}}},
			wantNil: true,
		},
		{
			name: "enable and disable",
			cur:  &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 1, Enabled: ptr(false)}, {Index: 2, Enabled: ptr(true)}, {Index: 3}}},
			des:  &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 2, Enabled: ptr(false)}, {Index: 1, Enabled: ptr(true)}, {Index: 3, Enabled: ptr(true)}}},
			want: []string{
				`PORT_ENABLE p1 v0 "disabled">"enabled"`,
				`PORT_ENABLE p2 v0 "enabled">"disabled"`,
			},
		},
		{
			name: "speed",
			cur: &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{
				{Index: 1}, {Index: 2, SpeedMbps: ptr(int32(100)), FullDuplex: ptr(false)}, {Index: 3, SpeedMbps: ptr(int32(1000))}, {Index: 4, SpeedMbps: ptr(int32(100))},
			}},
			des: &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{
				{Index: 1, SpeedMbps: ptr(int32(100)), FullDuplex: ptr(true)},
				{Index: 2, SpeedMbps: ptr(int32(0))},
				{Index: 3, SpeedMbps: ptr(int32(1000)), FullDuplex: ptr(true)},
				{Index: 4, SpeedMbps: ptr(int32(100)), FullDuplex: ptr(false)},
			}},
			want: []string{
				`PORT_SPEED p1 v0 "auto">"100F"`,
				`PORT_SPEED p2 v0 "100H">"auto"`,
				`PORT_SPEED p4 v0 "100F">"100H"`,
			},
		},
		{
			name: "name",
			cur:  &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 1, Name: "A"}, {Index: 2, Name: "B"}}},
			des:  &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 1, Name: "A"}, {Index: 2, Name: "C"}, {Index: 3, Name: ""}}},
			want: []string{`PORT_NAME p2 v0 "B">"C"`},
		},
		{
			name: "mirror on, change, off, unmanaged",
			cur:  &modelv1.SwitchConfig{},
			des:  &modelv1.SwitchConfig{Mirror: &modelv1.Mirror{Destination: 4, Sources: []int32{2, 1}}},
			want: []string{`MIRROR p4 v0 "off">"dst=4 src=1,2"`},
		},
		{
			name: "mirror source change",
			cur:  &modelv1.SwitchConfig{Mirror: &modelv1.Mirror{Destination: 4, Sources: []int32{1}}},
			des:  &modelv1.SwitchConfig{Mirror: &modelv1.Mirror{Destination: 4, Sources: []int32{2}}},
			want: []string{`MIRROR p4 v0 "dst=4 src=1">"dst=4 src=2"`},
		},
		{
			name: "mirror off",
			cur:  &modelv1.SwitchConfig{Mirror: &modelv1.Mirror{Destination: 4, Sources: []int32{1}}},
			des:  &modelv1.SwitchConfig{Mirror: &modelv1.Mirror{}},
			want: []string{`MIRROR p4 v0 "dst=4 src=1">"off"`},
		},
		{
			name: "mirror unmanaged",
			cur:  &modelv1.SwitchConfig{Mirror: &modelv1.Mirror{Destination: 4, Sources: []int32{1}}},
			des:  &modelv1.SwitchConfig{}, wantNil: true,
		},
		{
			name: "LAG create, change, delete",
			cur:  &modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 2, Ports: []int32{5, 6}}, {Id: 3, Ports: []int32{7, 8}}}},
			des:  &modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 1, Ports: []int32{2, 3}}, {Id: 2, Ports: []int32{6, 5, 4}}}},
			want: []string{
				`LAG p2 v0 "none">"ports=2,3"`,
				`LAG p4 v0 "ports=5,6">"ports=4,5,6"`,
				`LAG p7 v0 "ports=7,8">"none"`,
			},
		},
		{
			name: "LAG same ports different order", wantNil: true,
			cur: &modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 1, Ports: []int32{3, 2}}}},
			des: &modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 1, Ports: []int32{2, 3}}}},
		},
		{
			name: "VLAN delete in use and unused, VLAN 1 never",
			cur: &modelv1.SwitchConfig{Vlans: vlans(1, 10, 20, 30), Ports: []*modelv1.PortConfig{
				{Index: 1, Untagged: []int32{1}, Tagged: []int32{20}}, {Index: 2, Pvid: ptr(int32(30))},
			}},
			des: &modelv1.SwitchConfig{Vlans: vlans(10)},
			want: []string{
				`VLAN_DELETE p0 v20 "20">""[vlan-in-use]`,
				`VLAN_DELETE p0 v30 "30">""[vlan-in-use]`,
			},
		},
		{
			name: "VLAN in use through tag_all",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, TagAll: true}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1)},
			want: []string{`VLAN_DELETE p0 v10 "10">""[vlan-in-use]`},
		},
		{
			name: "VLAN delete of an unused VLAN has no tag",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}}}},
			des:  &modelv1.SwitchConfig{Vlans: vlans(1)},
			want: []string{`VLAN_DELETE p0 v10 "10">""`},
		},
		{
			name: "empty desired VLAN table is not managed",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10)},
			des:  &modelv1.SwitchConfig{}, wantNil: true,
		},
		{
			name: "order: creates, lag, ports, mirror, deletes",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 5), Ports: []*modelv1.PortConfig{{Index: 1, Enabled: ptr(true)}, {Index: 2, Enabled: ptr(true)}}},
			des: &modelv1.SwitchConfig{
				Vlans:  vlans(1, 7, 9),
				Ports:  []*modelv1.PortConfig{{Index: 2, Enabled: ptr(false)}, {Index: 1, Enabled: ptr(false)}},
				Mirror: &modelv1.Mirror{Destination: 3, Sources: []int32{1}},
				Lags:   []*modelv1.Lag{{Id: 1, Ports: []int32{4, 5}}},
			},
			want: []string{
				`VLAN_CREATE p0 v7 "">"7"`,
				`VLAN_CREATE p0 v9 "">"9"`,
				`LAG p4 v0 "none">"ports=4,5"`,
				`PORT_ENABLE p1 v0 "enabled">"disabled"`,
				`PORT_ENABLE p2 v0 "enabled">"disabled"`,
				`MIRROR p3 v0 "off">"dst=3 src=1"`,
				`VLAN_DELETE p0 v5 "5">""`,
			},
		},
		{
			name: "within a port: pvid, membership, enable, speed, name",
			cur:  &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, Pvid: ptr(int32(1)), Enabled: ptr(true)}}},
			des: &modelv1.SwitchConfig{Vlans: vlans(1, 10), Ports: []*modelv1.PortConfig{{
				Index: 1, Untagged: []int32{10}, Pvid: ptr(int32(10)), Enabled: ptr(false), SpeedMbps: ptr(int32(10)), Name: "Z",
			}}},
			want: []string{
				`PORT_PVID p1 v0 "1">"10"`,
				`PORT_MEMBERSHIP p1 v0 "U:1">"U:10"`,
				`PORT_ENABLE p1 v0 "enabled">"disabled"`,
				`PORT_SPEED p1 v0 "auto">"10F"`,
				`PORT_NAME p1 v0 "">"Z"`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Switch(tc.cur, tc.des)
			if tc.wantNil {
				if len(got) != 0 {
					t.Fatalf("expected no changes, got %v", summary(got))
				}
				return
			}
			if !slices.Equal(summary(got), tc.want) {
				t.Fatalf("got\n  %v\nwant\n  %v", summary(got), tc.want)
			}
		})
	}
}

func TestSwitchIsDeterministic(t *testing.T) {
	cur := &modelv1.SwitchConfig{Vlans: vlans(1, 2, 3)}
	des := &modelv1.SwitchConfig{Vlans: vlans(1, 9, 8, 7, 6)}
	for i := 0; i < 20; i++ {
		des.Ports = append(des.Ports, &modelv1.PortConfig{Index: int32(20 - i), Enabled: ptr(false)})
	}
	first := summary(Switch(cur, des))
	for i := 0; i < 5; i++ {
		if !slices.Equal(first, summary(Switch(cur, des))) {
			t.Fatal("order differs between runs")
		}
	}
	// The inputs are not changed.
	if des.Ports[0].GetIndex() != 20 {
		t.Fatal("Switch sorted its input")
	}
}

func TestSystem(t *testing.T) {
	cases := []struct {
		name string
		cur  *modelv1.SystemConfig
		des  *modelv1.SystemConfig
		want []string
	}{
		{"nil desired", &modelv1.SystemConfig{}, nil, nil},
		{
			"equal", &modelv1.SystemConfig{MgmtVlan: 1, Timezone: "UTC", NtpServers: []string{"a"}},
			&modelv1.SystemConfig{MgmtVlan: 1, Timezone: "UTC", NtpServers: []string{"a"}}, nil,
		},
		{
			"zero desired fields are not managed", &modelv1.SystemConfig{MgmtVlan: 5, Timezone: "UTC", NtpServers: []string{"a"}, SyslogHosts: []string{"h"}},
			&modelv1.SystemConfig{}, nil,
		},
		{"nil current", nil, &modelv1.SystemConfig{MgmtVlan: 20}, []string{`SYSTEM_MGMT_VLAN p0 v20 "">"20"`}},
		{"mgmt vlan", &modelv1.SystemConfig{MgmtVlan: 1}, &modelv1.SystemConfig{MgmtVlan: 20}, []string{`SYSTEM_MGMT_VLAN p0 v20 "1">"20"`}},
		{
			"all other fields", &modelv1.SystemConfig{NtpServers: []string{"a"}, Timezone: "UTC", SyslogHosts: []string{"h1"}},
			&modelv1.SystemConfig{NtpServers: []string{"a", "b"}, Timezone: "CET", SyslogHosts: []string{"h2"}},
			[]string{`SYSTEM_OTHER p0 v0 "a">"a,b"`, `SYSTEM_OTHER p0 v0 "UTC">"CET"`, `SYSTEM_OTHER p0 v0 "h1">"h2"`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := summary(System(tc.cur, tc.des)); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseMembership(t *testing.T) {
	cases := []struct {
		s    string
		vlan int32
		want MembershipState
	}{
		{"U:1 T:10,20", 1, Untagged},
		{"U:1 T:10,20", 20, Tagged},
		{"U:1 T:10,20", 30, NotMember},
		{"U:1,10", 10, Untagged},
		{"U:1 T:*", 7, Tagged},
		{"U:7 T:*", 7, Untagged},
		{"none", 1, NotMember},
		{"", 1, NotMember},
		{"garbage U", 1, NotMember},
		{"T:1,x,2", 2, Tagged},
	}
	for _, tc := range cases {
		if got := ParseMembership(tc.s, tc.vlan); got != tc.want {
			t.Errorf("ParseMembership(%q, %d) = %v, want %v", tc.s, tc.vlan, got, tc.want)
		}
	}
}

func TestPortsTouched(t *testing.T) {
	cases := []struct {
		name string
		ch   *modelv1.Change
		want []int32
	}{
		{"port change", &modelv1.Change{Kind: kEnable, Port: 3}, []int32{3}},
		{"port change without port", &modelv1.Change{Kind: kEnable}, nil},
		{"vlan create", &modelv1.Change{Kind: kCreate, Vlan: 10}, nil},
		{"mirror", &modelv1.Change{Kind: kMirror, Port: 4, OldValue: "off", NewValue: "dst=4 src=1,2"}, []int32{1, 2, 4}},
		{"mirror old and new", &modelv1.Change{Kind: kMirror, Port: 5, OldValue: "dst=4 src=1", NewValue: "dst=5 src=2"}, []int32{1, 2, 4, 5}},
		{"lag", &modelv1.Change{Kind: kLAG, Port: 2, OldValue: "none", NewValue: "ports=2,3,4"}, []int32{2, 3, 4}},
		{"lag unparsable strings fall back to port", &modelv1.Change{Kind: kLAG, Port: 6, NewValue: "weird"}, []int32{6}},
		{"system", &modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN, Vlan: 3}, nil},
		{"nil", nil, nil},
	}
	for _, tc := range cases {
		if got := PortsTouched(tc.ch); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestLAGPorts(t *testing.T) {
	lag := func(ports ...int32) *modelv1.SwitchConfig {
		return &modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 1, Ports: ports}}}
	}
	for _, tc := range []struct {
		cur, des *modelv1.SwitchConfig
		want     []int32
	}{
		{nil, lag(12, 3), []int32{3, 12}},
		{lag(2, 3), lag(3, 4), []int32{2, 3, 4}},
		{lag(2, 3), &modelv1.SwitchConfig{}, []int32{2, 3}},
		{lag(), &modelv1.SwitchConfig{}, nil},
		{lag(), lag(2, 3), []int32{2, 3}},
	} {
		chs := Switch(tc.cur, tc.des)
		if len(chs) != 1 {
			t.Fatalf("changes %v, want 1", chs)
		}
		if got, ok := LAGPorts(chs[0]); !ok || !slices.Equal(got, tc.want) {
			t.Errorf("%v: %v %v, want %v", chs, got, ok, tc.want)
		}
	}
	for _, v := range []string{"", "none", "weird", "ports=2,", "ports=2,x", "ports=-2"} {
		if got, ok := LAGPorts(&modelv1.Change{Kind: kLAG, Port: 2, OldValue: "none", NewValue: v}); ok {
			t.Errorf("%q: %v", v, got)
		}
	}
}

func TestLAGID(t *testing.T) {
	chs := Switch(&modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 2, Ports: []int32{5, 6}}}}, &modelv1.SwitchConfig{Lags: []*modelv1.Lag{{Id: 1, Ports: []int32{2, 3}}}})
	if len(chs) != 2 || LAGID(chs[0]) != 1 || LAGID(chs[1]) != 2 {
		t.Errorf("changes %v", chs)
	}
	for _, ch := range []*modelv1.Change{nil, {Kind: kLAG, Field: "weird"}, {Kind: kMirror, Field: "lag:1"}} {
		if id := LAGID(ch); id != 0 {
			t.Errorf("%v: %d", ch, id)
		}
	}
}
