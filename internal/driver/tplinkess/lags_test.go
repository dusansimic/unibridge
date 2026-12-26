// SPDX-License-Identifier: BSD-2-Clause

package tplinkess_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/davidlukac/escp-go/escptest"
	"github.com/davidlukac/escp-go/model"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// withLAGs returns cfg with LAG 1 on the ports, all ports enabled except the ones in off, and automatic speed.
func withLAGs(cfg *modelv1.SwitchConfig, off []int32, lag ...int32) *modelv1.SwitchConfig {
	cfg = proto.CloneOf(cfg)
	for _, pc := range cfg.Ports {
		pc.Enabled, pc.SpeedMbps = b(!slices.Contains(off, pc.GetIndex())), i32(0)
	}
	cfg.Mirror = &modelv1.Mirror{}
	if len(lag) > 0 {
		cfg.Lags = []*modelv1.Lag{{Id: 1, Ports: lag}}
	}
	return cfg
}

func lag(id int32, ports ...int32) *modelv1.Lag { return &modelv1.Lag{Id: id, Ports: ports} }

// openChanges returns the changes that are left. A VLAN without a port cannot exist on the switch, so it is not one.
func (r *orderRig) openChanges(cfg *modelv1.SwitchConfig) []string {
	r.t.Helper()
	plan, err := r.tg.PlanPorts(ctx(r.t), 1, cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, c := range plan.GetChanges() {
		if c.GetKind() != modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE {
			out = append(out, changeName(c))
		}
	}
	return out
}

// reset brings the switch to cfg without a fault and without checks.
func (r *orderRig) reset(cfg *modelv1.SwitchConfig) {
	r.t.Helper()
	for range 3 { // a LAG with a port that loses its last old VLAN needs two plans
		apply(r.t, r.tg, cfg)
		if len(r.openChanges(cfg)) == 0 {
			return
		}
	}
	r.t.Fatalf("reset: left %v", r.openChanges(cfg))
}

// lagFault applies to with a fault at one write.
func (r *orderRig) lagFault(from, to *modelv1.SwitchConfig, f fault, at int) (*modelv1.SwitchConfig, map[string]string) {
	r.t.Helper()
	r.reset(from)
	plan, res := r.apply(r.table(), to, f, at)
	if plan == nil {
		r.t.Fatal("the driver refused the config")
	}
	return r.config(), failedChanges(plan, res)
}

// Each write fails in turn. A port must not get a VLAN without its LAG (the rig checks this after each write), and the
// errors name what is not in effect.
func TestFailedWriteOfALAG(t *testing.T) {
	all := []int32{1, 20, 30}
	trunk := func(p int32) *modelv1.PortConfig { return access(p, 1, 20, 30) }
	target := config(vlanList(all...), trunk(3), trunk(4))
	target2 := config(vlanList(all...), trunk(5), trunk(6))
	numbered := func(cfg *modelv1.SwitchConfig, lags ...*modelv1.Lag) *modelv1.SwitchConfig {
		cfg = withLAGs(cfg, nil)
		cfg.Lags = lags
		return cfg
	}
	for _, tc := range []struct {
		name     string
		from, to *modelv1.SwitchConfig
	}{
		{"new LAG and new network", withLAGs(config(vlanList(1, 20), access(3, 20), access(4, 1, 20)), nil), withLAGs(target, nil, 3, 4)},
		{"LAG in effect, new network", withLAGs(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4), withLAGs(target, nil, 3, 4)},
		{"LAG in effect, deleted network", withLAGs(target, nil, 3, 4), withLAGs(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4)},
		{"one more port", withLAGs(config(vlanList(1, 20), access(2, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4), withLAGs(config(vlanList(all...), trunk(2), trunk(3), trunk(4)), nil, 2, 3, 4)},
		{"one port less", withLAGs(config(vlanList(all...), trunk(2), trunk(3), trunk(4)), nil, 2, 3, 4), withLAGs(config(vlanList(all...), access(2, 20), trunk(3), trunk(4)), nil, 3, 4)},
		{"LAG goes away", withLAGs(target, nil, 3, 4), withLAGs(config(vlanList(all...), access(3, 20), access(4, 30)), nil)},
		{"LAG with the ID of the other group", withLAGs(config(vlanList(1, 20), access(5, 20), access(6, 1, 20)), nil), withLAGs(target2, nil, 5, 6)},
		{"LAG moves to the other group", withLAGs(target, nil, 3, 4), withLAGs(target2, nil, 5, 6)},
		{
			"two LAGs with opposite IDs", withLAGs(config(vlanList(1, 20), access(3, 20)), nil),
			numbered(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20), access(5, 20), access(6, 20)), lag(1, 5, 6), lag(2, 3, 4)),
		},
		{"one port is disabled", withLAGs(config(vlanList(1, 20), access(3, 20), access(4, 1)), []int32{3}), withLAGs(target, nil, 3, 4)},
		{"both ports are disabled", withLAGs(config(vlanList(1, 20, 40), access(3, 40), access(4, 20)), []int32{3, 4}), withLAGs(target, nil, 3, 4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newOrderRig(t, nil, "2s")
			end, failed := r.lagFault(tc.from, tc.to, none, 0)
			if len(failed) != 0 {
				t.Fatalf("without a fault: %v", failed)
			}
			writes, order := r.writes, r.log
			if writes < 1 {
				t.Fatalf("%d writes", writes)
			}
			for at := 1; at <= writes; at++ {
				for _, f := range allFaults {
					where := fmt.Sprintf("%s at write %d of %q", faultNames[f], at, order)
					cfg, failed := r.lagFault(tc.from, tc.to, f, at)
					if len(cfg.GetLags()) == 0 && len(tc.to.GetLags()) > 0 {
						for _, p := range tc.to.GetLags()[0].GetPorts() {
							if was, is := tc.from.GetPorts()[p-1], cfg.GetPorts()[p-1]; !was.GetEnabled() && is.GetEnabled() && f != refusedOn {
								t.Errorf("%s: port %d is open without its LAG", where, p)
							}
						}
					}
					for i, was := range tc.from.GetPorts() {
						is, want := cfg.GetPorts()[i], tc.to.GetPorts()[i]
						if was.GetEnabled() || !is.GetEnabled() || sameVLANs(is, want) {
							continue
						}
						if f != refusedOn || !anyContains(failed, fmt.Sprintf("port %d is enabled, and it was not possible to disable it again", i+1)) {
							t.Errorf("%s: port %d was disabled, and it is open without its VLANs: %v", where, i+1, is)
						}
					}
					left := r.openChanges(tc.to)
					for _, name := range left {
						if failed[name] == "" {
							t.Errorf("%s: %s is not in effect and has no error", where, name)
						}
					}
					for name, err := range failed {
						if !slices.Contains(left, name) && !strings.HasPrefix(name, "CHANGE_KIND_VLAN_CREATE") {
							t.Errorf("%s: %s is in effect and has the error %q", where, name, err)
						}
					}
					apply(t, r.tg, tc.to)
					if got := r.config(); !proto.Equal(got, end) {
						t.Errorf("%s: a new plan gives\n %v\nwant\n %v", where, got, end)
					}
					if t.Failed() {
						t.FailNow()
					}
				}
			}
		})
	}
}

// A LAG write without an answer can be done or not, so the driver must look before the ports get their VLANs.
func TestLAGWriteWithoutAnswer(t *testing.T) {
	r := newOrderRig(t, nil, "200ms")
	from := withLAGs(config(vlanList(1, 20), access(3, 20), access(4, 1)), []int32{3})
	to := withLAGs(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4)
	for at, write := range map[int]string{1: "SetPort", 2: "SetLAG"} {
		cfg, failed := r.lagFault(from, to, answerLost, at)
		if !strings.HasPrefix(r.log[at-1], write) {
			t.Fatalf("write %d is not %s: %q", at, write, r.log)
		}
		if len(failed) != 0 || len(cfg.GetLags()) != 1 || !cfg.GetPorts()[2].GetEnabled() {
			t.Errorf("answer of %s lost: errors %v, port 3 %v, LAGs %v", write, failed, cfg.GetPorts()[2], cfg.GetLags())
		}
		cfg, failed = r.lagFault(from, to, requestLost, at)
		if len(failed) == 0 || len(cfg.GetLags()) != 0 || cfg.GetPorts()[2].GetEnabled() {
			t.Errorf("request of %s lost: errors %v, port 3 %v, LAGs %v", write, failed, cfg.GetPorts()[2], cfg.GetLags())
		}
	}
}

// Random ways between two configs with a LAG and disabled ports, with a failure at one write. The rig checks the rules
// after each write. UB_ORDER_SEEDS sets how many.
func TestFailedWriteOfALAGRandom(t *testing.T) {
	const parts = 4
	seeds := 40
	if n, err := strconv.Atoi(os.Getenv("UB_ORDER_SEEDS")); err == nil {
		seeds = n
	}
	random := func(rnd *rand.Rand, pool []int32) *modelv1.SwitchConfig {
		pick := func(ports []int32, n int) []int32 {
			rnd.Shuffle(len(ports), func(i, j int) { ports[i], ports[j] = ports[j], ports[i] })
			slices.Sort(ports[:n])
			return ports[:n]
		}
		cfg := randomConfig(rnd, pool, false)
		cfg = withLAGs(cfg, pick([]int32{2, 3, 4, 5}, rnd.IntN(3)))
		switch rnd.IntN(6) {
		case 0:
		case 1, 2: // two LAGs with the IDs in any order, in one group or two, or over the border between the groups
			ports, id := pick([]int32{1, 2, 3, 4, 5, 6}, 6), 1+rnd.Int32N(2)
			rnd.Shuffle(len(ports), func(i, j int) { ports[i], ports[j] = ports[j], ports[i] })
			cfg.Lags = []*modelv1.Lag{lag(id, ports[:2]...), lag(3-id, ports[2:4]...)}
		default:
			cfg.Lags = []*modelv1.Lag{lag(1+rnd.Int32N(2), pick([]int32{2, 3, 4}, 2+rnd.IntN(2))...)}
		}
		return cfg
	}
	for part := range parts {
		t.Run(strconv.Itoa(part), func(t *testing.T) {
			t.Parallel()
			r := newOrderRig(t, nil, "2s")
			ways, made := 0, 0
			for seed := part; seed < seeds; seed += parts {
				rnd := rand.New(rand.NewPCG(uint64(seed), 62))
				from, to := random(rnd, []int32{1, 10, 20, 30}), random(rnd, []int32{1, 20, 30, 40})
				if _, err := r.tg.PlanPorts(ctx(t), 1, from); err == nil { // else the way starts from what the switch has
					apply(t, r.tg, from)
				}
				f := append([]fault{none}, allFaults...)[rnd.IntN(len(allFaults)+1)]
				plan, res := r.apply(r.table(), to, f, 1+rnd.IntN(6))
				if plan == nil {
					continue
				}
				ways++
				failed := failedChanges(plan, res)
				for _, name := range r.openChanges(to) {
					if failed[name] == "" {
						t.Errorf("%s at write %d of %q: %s is not in effect and has no error", faultNames[f], r.at, r.log, name)
					}
				}
				if len(r.config().GetLags()) > 0 {
					made++
				}
				if t.Failed() {
					t.Fatalf("seed %d, from %v\nto %v", seed, from, to)
				}
			}
			t.Logf("%d ways, %d end with a LAG", ways, made)
			if ways < seeds/parts/2 || made == 0 {
				t.Fatalf("only %d ways are possible, %d end with a LAG", ways, made)
			}
		})
	}
}

// Rules of the switch and of the driver that refuse a LAG. Its ports stay as they are, and the rest of the push is applied.
func TestRefusedLAGKeepsItsPorts(t *testing.T) {
	from := withLAGs(config(vlanList(1, 20, 40), access(2, 20), access(3, 20), access(4, 1)), nil)
	trunk := func(p int32) *modelv1.PortConfig { return access(p, 1, 20, 30) }
	to := withLAGs(config(vlanList(1, 20, 30), access(2, 30), trunk(3), trunk(4)), nil, 3, 4)
	for _, tc := range []struct {
		name      string
		change    func(from, to *modelv1.SwitchConfig)
		protected []int32
		why       string
		writes    bool // the LAG is written: only the switch can refuse it
	}{
		{"half duplex", func(_, to *modelv1.SwitchConfig) {
			to.Ports[2].SpeedMbps, to.Ports[2].FullDuplex = i32(100), b(false)
			to.Ports[3].SpeedMbps, to.Ports[3].FullDuplex = i32(100), b(false)
		}, nil, "half duplex", true},
		{"not the same speed", func(_, to *modelv1.SwitchConfig) { to.Ports[3].SpeedMbps = i32(100) }, nil, "auto-negotiation", true},
		{"not the same speed, disabled port", func(from, to *modelv1.SwitchConfig) {
			from.Ports[2].Enabled = b(false)
			to.Ports[3].SpeedMbps = i32(100)
		}, nil, "auto-negotiation", true},
		{"mirrored port", func(_, to *modelv1.SwitchConfig) {
			to.Mirror = &modelv1.Mirror{Destination: 6, Sources: []int32{3}}
		}, nil, "mirrored", true},
		{"a port stays disabled", func(from, to *modelv1.SwitchConfig) { from.Ports[2].Enabled, to.Ports[2].Enabled = b(false), nil }, nil, "port 3 is disabled", false},
		{"a port becomes disabled", func(_, to *modelv1.SwitchConfig) { to.Ports[2].Enabled = b(false) }, nil, "port 3 is disabled", false},
		{"a disabled port has a VLAN of nobody", func(from, _ *modelv1.SwitchConfig) {
			from.Ports[2].Enabled, from.Ports[2].Untagged, from.Ports[2].Pvid = b(false), []int32{40}, i32(40)
		}, nil, "it has VLAN 40", false},
		{"protected port", func(_, _ *modelv1.SwitchConfig) {}, []int32{4}, "protected ports 4", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			from, to := proto.CloneOf(from), proto.CloneOf(to)
			tc.change(from, to)
			r := newOrderRig(t, tc.protected, "2s")
			r.reset(from)
			before := r.config()
			plan, res := r.apply(r.table(), to, none, 0)
			after, failed := r.config(), failedChanges(plan, res)
			for _, p := range []int32{3, 4} {
				was, is := before.GetPorts()[p-1], after.GetPorts()[p-1]
				if !slices.Equal(was.GetUntagged(), is.GetUntagged()) || !slices.Equal(was.GetTagged(), is.GetTagged()) || was.GetPvid() != is.GetPvid() {
					t.Errorf("port %d changed from %v to %v", p, was, is)
				}
				if !was.GetEnabled() && is.GetEnabled() {
					t.Errorf("port %d is enabled without its LAG", p)
				}
				if slices.Contains(tc.protected, p) {
					continue
				}
				if e := failed[fmt.Sprintf("CHANGE_KIND_PORT_MEMBERSHIP port=%d vlan=0", p)]; !strings.Contains(e, tc.why) {
					t.Errorf("port %d: error %q, want %q", p, e, tc.why)
				}
			}
			lagChange := "CHANGE_KIND_LAG port=3 vlan=0"
			if tc.protected != nil {
				lagChange = "CHANGE_KIND_LAG refused 3"
			}
			if e := failed[lagChange]; !strings.Contains(e, tc.why) || len(after.GetLags()) != 0 {
				t.Errorf("LAG: error %q, want %q, LAGs %v", e, tc.why, after.GetLags())
			}
			if pc := after.GetPorts()[1]; pc.GetPvid() != 30 || !slices.Equal(pc.GetUntagged(), []int32{30}) {
				t.Errorf("port 2 must move: %v, errors %v", pc, failed)
			}
			if wrote := slices.ContainsFunc(r.log, func(w string) bool { return strings.HasPrefix(w, "SetLAG") }); wrote != tc.writes {
				t.Errorf("LAG written: %v, want %v: %q", wrote, tc.writes, r.log)
			}
		})
	}
}

// The switch refuses a LAG with a port of the mirror session, so the session must go first.
func TestMirrorIsRemovedBeforeALAG(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	from := withLAGs(config(vlanList(1, 20)), nil)
	from.Mirror = &modelv1.Mirror{Destination: 3, Sources: []int32{6}}
	r.reset(from)
	to := withLAGs(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4)
	if plan, res := r.apply(r.table(), to, none, 0); len(failedChanges(plan, res)) != 0 {
		t.Fatalf("errors: %v", failedChanges(plan, res))
	}
}

func sameVLANs(a, b *modelv1.PortConfig) bool {
	return a.GetPvid() == b.GetPvid() && slices.Equal(a.GetUntagged(), b.GetUntagged()) && slices.Equal(a.GetTagged(), b.GetTagged())
}

func anyContains(failed map[string]string, text string) bool {
	for _, e := range failed {
		if strings.Contains(e, text) {
			return true
		}
	}
	return false
}

// The switch does not answer for some time after a write. The port that was enabled for the LAG must be disabled again, or an
// error must say that it is open.
func TestOutageAfterALAGWrite(t *testing.T) {
	from := withLAGs(config(vlanList(1, 20), access(3, 20), access(4, 1)), []int32{3})
	to := withLAGs(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4)
	for _, tc := range []struct {
		name  string
		write model.Method
		lose  int
		open  bool
		error string
	}{
		{"the read after the LAG", model.MethodSetLAG, 4, false, "read switch after the LAG writes"},
		{"everything after the LAG", model.MethodSetLAG, 1000, true, "read switch after the LAG writes"},
		{"everything after a VLAN write", model.MethodSetDot1QVLAN, 1000, true, "could not verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newOrderRig(t, nil, "200ms")
			r.reset(from)
			lost := false
			r.onWrite = func(op model.Operation) {
				if op.Name == tc.write && !lost {
					lost = true
					r.mu.Lock()
					r.lose = tc.lose
					r.mu.Unlock()
				}
			}
			plan, err := r.tg.PlanPorts(ctx(t), 1, to)
			if err != nil {
				t.Fatal(err)
			}
			r.from, r.to, r.closed = r.table(), to, model.PortID(3).AsSet()
			res, err := r.tg.ApplyPorts(ctx(t), 1, plan)
			if err != nil {
				t.Fatal(err)
			}
			r.to = nil
			r.mu.Lock()
			r.lose = 0
			r.mu.Unlock()
			pc, failed := r.config().GetPorts()[2], failedChanges(plan, res)
			if !lost || pc.GetEnabled() != tc.open || sameVLANs(pc, to.Ports[2]) || !anyContains(failed, tc.error) {
				t.Errorf("port 3 %v, errors %v", pc, failed)
			}
			if anyContains(failed, "port 3 is enabled, and it was not possible to disable it again") != tc.open {
				t.Errorf("open %v, errors %v", tc.open, failed)
			}
		})
	}
}

// A disabled port has only a tagged VLAN, and its PVID is an old one. It must not open with this PVID.
func TestOldPVIDOfADisabledLAGPort(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	r.reset(withLAGs(config(vlanList(1, 20, 40), access(3, 1, 20), access(4, 1), access(5, 40)), []int32{3}))
	q := r.table()
	port3 := model.PortID(3).AsSet()
	for i := range q.VLANs {
		q.VLANs[i].Untagged = q.VLANs[i].Untagged.Minus(port3)
	}
	for i := range q.PVIDs {
		if q.PVIDs[i].Port == 3 {
			q.PVIDs[i].PVID = 40
		}
	}
	r.seed(q)
	plan, res := applyResult(t, r.tg, withLAGs(config(vlanList(1, 20, 40), access(3, 1, 20), access(4, 1, 20), access(5, 40)), nil, 3, 4))
	if failed := failedChanges(plan, res); !strings.Contains(failed["CHANGE_KIND_LAG port=3 vlan=0"], "it has VLAN 40") {
		t.Errorf("errors: %v", failed)
	}
	if r.config().GetPorts()[2].GetEnabled() {
		t.Error("port 3 is open")
	}
}

func applyResult(t *testing.T, tg driver.SwitchFacet, cfg *modelv1.SwitchConfig) (*modelv1.SwitchPlan, *modelv1.ApplyResult) {
	t.Helper()
	plan, err := tg.PlanPorts(ctx(t), 1, cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tg.ApplyPorts(ctx(t), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	return plan, res
}

// The ports of a refused LAG keep a VLAN that other ports need too: the rest of the push must work all the same.
func TestRestOfThePushWithoutTheLAG(t *testing.T) {
	refusedLAG := func(cfg *modelv1.SwitchConfig) *modelv1.SwitchConfig {
		cfg = withLAGs(cfg, nil, 3, 4)
		cfg.Ports[3].SpeedMbps = i32(100) // the switch refuses the LAG
		return cfg
	}
	others := func(cfg *modelv1.SwitchConfig, vlan int32) *modelv1.SwitchConfig {
		for _, p := range []int32{2, 5, 6, 7, 8} {
			cfg.Ports[p-1] = access(p, vlan)
		}
		return cfg
	}
	t.Run("only the LAG would be in VLAN 1", func(t *testing.T) {
		t.Parallel()
		r := newOrderRig(t, nil, "2s")
		r.reset(withLAGs(others(config(vlanList(1, 20), access(1, 1), access(3, 20), access(4, 20)), 20), nil))
		to := refusedLAG(others(config(vlanList(1, 20, 30), access(1, 20), access(3, 1, 20), access(4, 1, 20)), 30))
		plan, res := r.apply(r.table(), to, none, 0)
		cfg, failed := r.config(), failedChanges(plan, res)
		if p := cfg.GetPorts(); p[0].GetPvid() != 1 || p[1].GetPvid() != 30 || p[2].GetPvid() != 20 || len(cfg.GetLags()) != 0 {
			t.Fatalf("config %v, errors %v", cfg, failed)
		}
		for _, key := range []string{"CHANGE_KIND_PORT_MEMBERSHIP port=1 vlan=0", "CHANGE_KIND_PORT_PVID port=1 vlan=0", "CHANGE_KIND_LAG port=3 vlan=0"} {
			if !strings.Contains(failed[key], "auto-negotiation") {
				t.Errorf("%s: error %q does not have the reason", key, failed[key])
			}
		}
		if failed["CHANGE_KIND_PORT_MEMBERSHIP port=6 vlan=0"] != "" {
			t.Errorf("errors: %v", failed)
		}
	})
	t.Run("the port that stays in VLAN 1 is not of the other LAG", func(t *testing.T) {
		t.Parallel()
		r := newOrderRig(t, nil, "2s")
		r.reset(withLAGs(others(config(vlanList(1, 20), access(1, 20), access(3, 20), access(4, 20)), 1), nil))
		to := refusedLAG(others(config(vlanList(1, 20, 30), access(1, 20), access(3, 1, 20), access(4, 1, 20)), 30))
		to.Ports[1] = proto.CloneOf(to.Ports[0]) // port 2 leaves VLAN 1 too, but it must not be the only choice
		to.Ports[1].Index = 2
		to.Lags = append(to.Lags, &modelv1.Lag{Id: 2, Ports: []int32{5, 6}})
		from := r.config()
		from.Ports[1] = proto.CloneOf(to.Ports[1])
		r.reset(from)
		plan, res := r.apply(r.table(), to, none, 0)
		cfg, failed := r.config(), failedChanges(plan, res)
		if p := cfg.GetPorts(); len(cfg.GetLags()) != 1 || p[4].GetPvid() != 30 || p[5].GetPvid() != 30 || p[6].GetPvid() != 1 || p[7].GetPvid() != 30 {
			t.Fatalf("config %v, errors %v", cfg, failed)
		}
	})
	t.Run("the LAG has the PVID of a deleted VLAN", func(t *testing.T) {
		t.Parallel()
		r := newOrderRig(t, nil, "2s")
		r.reset(withLAGs(config(vlanList(1, 20), access(3, 20, 1), access(4, 20, 1)), nil))
		to := refusedLAG(config(vlanList(1, 30), access(3, 1, 30), access(4, 1, 30)))
		plan, res := r.apply(r.table(), to, none, 0)
		cfg, failed := r.config(), failedChanges(plan, res)
		if pc := cfg.GetPorts()[2]; pc.GetPvid() != 20 || !slices.Equal(pc.GetUntagged(), []int32{20}) || failed["CHANGE_KIND_VLAN_DELETE port=0 vlan=20"] == "" {
			t.Errorf("port 3 %v, errors %v", pc, failed)
		}
	})
}

// The table is full, because the ports of the refused LAG keep a VLAN that the push deletes. The error must have the reason.
func TestFullTableWithoutTheLAG(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	r.max = 3
	r.reset(withLAGs(config(vlanList(1, 20, 40), access(3, 40), access(4, 40), access(5, 20)), nil))
	r.seed(r.table())
	to := withLAGs(config(vlanList(1, 20, 30), access(3, 1), access(4, 1), access(5, 20), access(6, 30)), nil, 3, 4)
	to.Ports[3].SpeedMbps = i32(100)
	plan, res := r.apply(r.table(), to, none, 0)
	failed := failedChanges(plan, res)
	if e := failed["CHANGE_KIND_PORT_MEMBERSHIP port=6 vlan=0"]; !strings.Contains(e, "at most 3 VLANs") || !strings.Contains(e, "auto-negotiation") {
		t.Errorf("errors: %v", failed)
	}
}

// The switch makes one LAG and refuses the other one, and then the table is full. The port that was enabled for the good LAG
// does not get its VLANs, so it must be disabled again.
func TestFullTableClosesThePortOfTheOtherLAG(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	r.max = 3
	r.reset(withLAGs(config(vlanList(1, 20, 40), access(2, 20), access(3, 1), access(5, 40), access(6, 40)), []int32{3}))
	to := withLAGs(config(vlanList(1, 20, 30), access(2, 20), access(3, 1, 30), access(4, 1, 30), access(5, 1), access(6, 1)), nil, 3, 4)
	to.Lags = append(to.Lags, &modelv1.Lag{Id: 2, Ports: []int32{5, 6}})
	to.Ports[5].SpeedMbps = i32(100)
	r.seed(r.table())
	plan, res := r.apply(r.table(), to, none, 0)
	cfg, failed := r.config(), failedChanges(plan, res)
	if !strings.Contains(failed["CHANGE_KIND_PORT_ENABLE port=3 vlan=0"], "at most 3 VLANs") || len(cfg.GetLags()) != 1 || cfg.GetPorts()[2].GetEnabled() {
		t.Errorf("config %v, errors %v", cfg, failed)
	}
}

// The LAG disappears while the driver writes the VLANs. The result must have an error for it.
func TestLAGGoesAwayInTheApply(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	r.reset(withLAGs(config(vlanList(1, 20), access(3, 20), access(4, 1)), nil))
	to := withLAGs(config(vlanList(1, 20), access(3, 20), access(4, 20)), nil, 3, 4)
	gone := false
	r.onWrite = func(op model.Operation) {
		if op.Name == model.MethodSetPVIDs && !gone {
			gone = true
			r.sw.EnableRows(tlvLAG, append([]byte{1}, model.PortSet(0).Mask()...), append([]byte{2}, model.PortSet(0).Mask()...))
			r.to.Lags = nil // the rules for the ports of the LAG are not true any more
		}
	}
	plan, res := r.apply(r.table(), proto.CloneOf(to), none, 0)
	if e := failedChanges(plan, res)["CHANGE_KIND_LAG port=3 vlan=0"]; !gone || e == "" {
		t.Errorf("gone %v, errors %v, writes %q", gone, failedChanges(plan, res), r.log)
	}
}

// The LAG of the switch changes by hand after the plan was made. Its ports then get no VLAN from the plan.
func TestLAGChangedAfterThePlan(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	lag := withLAGs(config(vlanList(1), access(3, 1), access(4, 1)), nil, 3, 4)
	r.reset(lag)
	to := withLAGs(config(vlanList(1, 20), access(3, 1, 20), access(4, 1, 20)), nil, 3, 4)
	plan, err := r.tg.PlanPorts(ctx(t), 1, to)
	if err != nil {
		t.Fatal(err)
	}
	r.reset(withLAGs(config(vlanList(1), access(3, 1), access(4, 1)), nil))
	res, err := r.tg.ApplyPorts(ctx(t), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	if e := failedChanges(plan, res)["CHANGE_KIND_PORT_MEMBERSHIP port=3 vlan=0"]; !strings.Contains(e, "the LAG of the switch in the ports 1-4 was changed") {
		t.Errorf("errors: %v", failedChanges(plan, res))
	}
	if pc := r.config().GetPorts()[2]; len(pc.GetTagged()) != 0 {
		t.Errorf("port 3 got a VLAN: %v", pc)
	}
}

// lagPorts returns the ports of the LAGs of a config, by the group of the switch.
func lagPorts(cfg *modelv1.SwitchConfig) string {
	var out []string
	for _, l := range cfg.GetLags() {
		out = append(out, fmt.Sprintf("%d:%v", l.GetId(), l.GetPorts()))
	}
	return strings.Join(out, " ")
}

// setLAGs changes the LAGs of the switch by hand, also of a protected port.
func (r *orderRig) setLAGs(lags ...*modelv1.Lag) {
	rows := [][]byte{append([]byte{1}, model.PortSet(0).Mask()...), append([]byte{2}, model.PortSet(0).Mask()...)}
	for _, l := range lags {
		rows[l.GetId()-1] = append([]byte{byte(l.GetId())}, setOf(l.GetPorts()).Mask()...)
	}
	r.sw.EnableRows(tlvLAG, rows...)
}

// UniFi numbers its LAGs 1 and 2, in any order. The ports of a LAG give its group on the switch.
func TestGroupOfALAG(t *testing.T) {
	const border, second = "the switch makes a LAG only of 2 to 4 ports that are all in the ports 1-4 or all in the ports 5-8", "the switch can have only one LAG in the ports "
	type lags = []*modelv1.Lag
	for _, tc := range []struct {
		name     string
		from, to lags
		prot     []int32
		want     string            // the LAGs of the switch
		refused  map[string]string // the ports of each LAG that is not made, with the reason
	}{
		{"first LAG in ports 5-8", nil, lags{lag(1, 5, 6)}, nil, "2:[5 6]", nil},
		{"only LAG has the ID 2", nil, lags{lag(2, 2, 3)}, nil, "1:[2 3]", nil},
		{"opposite IDs", nil, lags{lag(1, 7, 8), lag(2, 1, 2, 3, 4)}, nil, "1:[1 2 3 4] 2:[7 8]", nil},
		{"ID above 2", nil, lags{lag(7, 6, 8)}, nil, "2:[6 8]", nil},
		{"LAG that exists", lags{lag(1, 2, 3)}, lags{lag(1, 2, 3)}, nil, "1:[2 3]", nil},
		{"LAG that exists gets another ID", lags{lag(1, 2, 3)}, lags{lag(2, 2, 3), lag(1, 5, 6)}, nil, "1:[2 3] 2:[5 6]", nil},
		{"other ports in the group", lags{lag(1, 5, 6, 7)}, lags{lag(1, 6, 8)}, nil, "2:[6 8]", nil},
		{"moves to the other group", lags{lag(1, 2, 3)}, lags{lag(1, 6, 7)}, nil, "2:[6 7]", nil},
		{"both change places", lags{lag(1, 2, 3), lag(2, 5, 6)}, lags{lag(1, 7, 8), lag(2, 1, 2)}, nil, "1:[1 2] 2:[7 8]", nil},

		{"over the border", nil, lags{lag(1, 4, 5)}, nil, "", map[string]string{"4,5": border}},
		{"over the border, and a good one", nil, lags{lag(1, 4, 5), lag(2, 2, 3)}, nil, "1:[2 3]", map[string]string{"4,5": border}},
		{"one more port over the border: the LAG stays", lags{lag(1, 3, 4)}, lags{lag(1, 3, 4, 5)}, nil, "1:[3 4]", map[string]string{"3,4,5": border}},
		{"another port over the border: the LAG goes away", lags{lag(1, 3, 4)}, lags{lag(1, 4, 5)}, nil, "", map[string]string{"4,5": border}},
		{"two in one group", nil, lags{lag(2, 1, 2), lag(1, 3, 4)}, nil, "1:[3 4]", map[string]string{"1,2": second + "1-4, and that is the LAG of the ports 3,4"}},
		{"second one in a group", lags{lag(1, 7, 8)}, lags{lag(1, 5, 6), lag(2, 7, 8)}, nil, "2:[7 8]", map[string]string{"5,6": second + "5-8, and that is the LAG of the ports 7,8"}},
		{"second one, and the first changes", lags{lag(1, 1, 2, 3)}, lags{lag(1, 3, 4), lag(2, 1, 2)}, nil, "1:[1 2]", map[string]string{"3,4": second + "1-4"}},
		{"a refused LAG keeps the group of the LAG that stays", lags{lag(1, 3, 4)}, lags{lag(1, 3, 4, 5), lag(2, 1, 2)}, nil, "1:[3 4]", map[string]string{"3,4,5": border, "1,2": second + "1-4, and that is the LAG of the ports 3,4"}},
		{"a LAG with a protected port takes no group", nil, lags{lag(1, 1, 2), lag(2, 3, 4)}, []int32{1}, "1:[3 4]", map[string]string{"1,2": "protected ports 1"}},
		{"a LAG with a protected port that exists", lags{lag(1, 1, 2)}, lags{lag(1, 3, 4), lag(2, 1, 2)}, []int32{1}, "1:[1 2]", map[string]string{"3,4": second + "1-4, and that is the LAG of the ports 1,2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			from := withLAGs(config(vlanList(1, 20, 30)), nil)
			from.Lags = tc.from
			to := withLAGs(config(vlanList(1, 20, 30)), nil)
			to.Lags = tc.to
			refused := slices.Clone(tc.prot) // the ports that stay as they are
			for _, l := range tc.to {
				reason := tc.refused[strings.Trim(strings.ReplaceAll(fmt.Sprint(l.GetPorts()), " ", ","), "[]")]
				for _, p := range l.GetPorts() {
					to.Ports[p-1] = access(p, 1, 20)
					to.Ports[p-1].Enabled, to.Ports[p-1].SpeedMbps = b(true), i32(0)
					if reason != "" {
						refused = append(refused, p)
					}
				}
			}
			free := int32(1) // a port without a LAG
			for slices.ContainsFunc(tc.to, func(l *modelv1.Lag) bool { return slices.Contains(l.GetPorts(), free) }) {
				free++
			}
			to.Ports[free-1] = access(free, 30, 20) // also in VLAN 20, because a VLAN without a port cannot exist
			to.Ports[free-1].Enabled, to.Ports[free-1].SpeedMbps = b(true), i32(0)
			r := newOrderRig(t, tc.prot, "2s")
			if len(tc.prot) == 0 {
				r.reset(from)
			} else {
				r.setLAGs(tc.from...)
			}
			before := r.config()
			plan, res := r.apply(r.table(), to, none, 0)
			cfg, failed := r.config(), failedChanges(plan, res)
			if got := lagPorts(cfg); got != tc.want {
				t.Errorf("LAGs %q, want %q", got, tc.want)
			}
			for i, pc := range cfg.GetPorts() {
				want := to.GetPorts()[i]
				if slices.Contains(refused, pc.GetIndex()) {
					want = before.GetPorts()[i]
				}
				if !sameVLANs(pc, want) {
					t.Errorf("port %d is %v, want %v", i+1, pc, want)
				}
			}
			for i, c := range plan.GetChanges() {
				switch c.GetKind() {
				case modelv1.ChangeKind_CHANGE_KIND_LAG:
					ports := strings.TrimPrefix(c.GetNewValue(), "ports=")
					e := res.GetResults()[i].GetError()
					if reason, bad := tc.refused[ports]; bad && (!strings.Contains(e, "the LAG of the ports "+ports+" ") || !strings.Contains(e, reason)) || !bad && e != "" {
						t.Errorf("LAG of %s: error %q, want %q", ports, e, reason)
					}
				default:
					if e := res.GetResults()[i].GetError(); (e != "") != slices.Contains(refused, c.GetPort()) {
						t.Errorf("%s: error %q", changeName(c), e)
					}
				}
			}
			// The same push again: only the refused changes are left, and nothing is written.
			again, res := r.apply(r.table(), to, none, 0)
			if r.writes != 0 || len(again.GetChanges()) != len(failed) || len(failedChanges(again, res)) != len(failed) {
				t.Errorf("the second apply writes %q, changes %v, first errors %v", r.log, again.GetChanges(), failed)
			}
			if got := lagPorts(r.config()); got != tc.want {
				t.Errorf("LAGs %q after the second apply, want %q", got, tc.want)
			}
		})
	}
}

// A plan can wait for approval. The LAGs of the switch can change in this time, but the plan must do what the user has seen.
func TestGroupOfALAGInAHeldPlan(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	from := withLAGs(config(vlanList(1, 20)), nil)
	r.reset(from)
	to := withLAGs(config(vlanList(1, 20), access(1, 1, 20), access(2, 1, 20), access(3, 20, 1), access(4, 20, 1)), nil)
	to.Lags = []*modelv1.Lag{lag(1, 1, 2), lag(2, 3, 4)}
	plan, err := r.tg.PlanPorts(ctx(t), 1, to)
	if err != nil {
		t.Fatal(err)
	}
	r.reset(withLAGs(from, nil, 3, 4))
	res, err := r.tg.ApplyPorts(ctx(t), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	cfg, failed := r.config(), failedChanges(plan, res)
	if lagPorts(cfg) != "1:[1 2]" || !sameVLANs(cfg.GetPorts()[0], to.Ports[0]) || cfg.GetPorts()[2].GetPvid() != 1 {
		t.Errorf("config %v", cfg)
	}
	if e := failed["CHANGE_KIND_PORT_MEMBERSHIP port=3 vlan=0"]; !strings.Contains(e, "that is the LAG of the ports 1,2") || failed["CHANGE_KIND_LAG port=1 vlan=0"] != "" {
		t.Errorf("errors: %v", failed)
	}
}

// setMirror makes a mirror session by hand, also with a protected port.
func (r *orderRig) setMirror(dst, src model.PortID) {
	v := append([]byte{1, byte(dst)}, src.AsSet().Mask()...)
	r.sw.EnableRows(escptest.TLVType(16640), append(v, src.AsSet().Mask()...))
}

// The gate does not hold the removal of a LAG with a protected port, because the driver refuses it. So the driver must refuse
// each change with this tag, also when a person took the protected port away after the plan.
func TestProtectedChangeStaysRefused(t *testing.T) {
	cfg := func(change func(*modelv1.SwitchConfig)) *modelv1.SwitchConfig {
		cfg := withLAGs(config(vlanList(1, 20), access(5, 20)), nil)
		change(cfg)
		return cfg
	}
	// What the switch has at the time of the plan and at the time of the apply, and what UniFi wants.
	for _, tc := range []struct {
		name          string
		before, after func(r *orderRig)
		to            *modelv1.SwitchConfig
		change        string
	}{
		{
			"LAG removed", func(r *orderRig) { r.setLAGs(lag(1, 1, 2)) }, func(r *orderRig) { r.setLAGs(lag(1, 2, 3)) },
			cfg(func(*modelv1.SwitchConfig) {}), "CHANGE_KIND_LAG port=1 vlan=0",
		},
		{
			"LAG with the group of another one", func(r *orderRig) { r.setLAGs(lag(1, 1, 2)) }, func(r *orderRig) { r.setLAGs(lag(1, 2, 3)) },
			cfg(func(c *modelv1.SwitchConfig) {
				c.Lags = []*modelv1.Lag{lag(2, 3, 4)}
				c.Ports[2], c.Ports[3] = access(3, 1, 20), access(4, 1, 20)
			}), "CHANGE_KIND_LAG port=1 vlan=0",
		},
		{
			"new LAG", func(*orderRig) {}, func(*orderRig) {},
			cfg(func(c *modelv1.SwitchConfig) { c.Lags = []*modelv1.Lag{lag(1, 1, 2)} }), "CHANGE_KIND_LAG refused 3",
		},
		{
			"mirror", func(r *orderRig) { r.setMirror(6, 1) }, func(r *orderRig) { r.setMirror(6, 7) },
			cfg(func(*modelv1.SwitchConfig) {}), "CHANGE_KIND_MIRROR port=6 vlan=0",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newOrderRig(t, []int32{1}, "2s")
			r.reset(cfg(func(*modelv1.SwitchConfig) {}))
			tc.before(r)
			plan, err := r.tg.PlanPorts(ctx(t), 1, tc.to)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(plan.GetChanges(), func(c *modelv1.Change) bool {
				return changeName(c) == tc.change && slices.Contains(c.GetTags(), diff.TagProtected)
			}) {
				t.Fatalf("%s has no tag: %v", tc.change, plan.GetChanges())
			}
			tc.after(r)
			writes := r.sw.WriteCount()
			res, err := r.tg.ApplyPorts(ctx(t), 1, plan)
			if err != nil {
				t.Fatal(err)
			}
			if n := r.sw.WriteCount() - writes; n != 0 {
				t.Errorf("%d writes, now the switch has %v", n, r.config())
			}
			failed := failedChanges(plan, res)
			for _, c := range plan.GetChanges() {
				if !strings.HasPrefix(failed[changeName(c)], "refused: ") {
					t.Errorf("%s: error %q", changeName(c), failed[changeName(c)])
				}
			}
		})
	}
}
