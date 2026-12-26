// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// stagedFile has the changes of the Wi-Fi config that another program did not save yet. `uci commit` of the driver
// would save them too.
const stagedFile = "/tmp/.uci/wireless"

var errStaged = errors.New("another program has changes of the Wi-Fi config that are not saved yet")

func (t *Target) staged() error {
	info, err := os.Stat(t.path(stagedFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.Size() > 0:
		return errStaged
	}
	return nil
}

// PlanWireless compares the config of the device with desired. It does not write.
func (t *Target) PlanWireless(ctx context.Context, unit int32, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	if desired == nil {
		return &modelv1.WirelessPlan{}, nil
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return nil, fmt.Errorf("openwrt plan: %w", err)
	}
	defer unlock()
	plan, err := t.plan(ctx, desired)
	if err != nil {
		return nil, fmt.Errorf("openwrt plan: %w", err)
	}
	return plan, nil
}

func (t *Target) plan(ctx context.Context, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, error) {
	for _, w := range desired.GetWlans() {
		t.addSecret(w.GetPassphrase())
	}
	if err := t.staged(); err != nil {
		return nil, err
	}
	cfg, raw, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, err
	}
	current, err := t.current(cfg)
	if err != nil {
		return nil, err
	}
	info, err := t.info(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := diff.ValidateWireless(info, desired); err != nil {
		return nil, &driver.RefusedError{Reason: t.mask(err.Error())}
	}
	for _, w := range desired.GetWlans() {
		if !validIDRe.MatchString(w.GetId()) {
			return nil, &driver.RefusedError{Reason: fmt.Sprintf("WLAN %q: the id must have 1 to 32 letters, digits, _ or -", w.GetId())}
		}
	}
	changes := diff.Wireless(current, desired)
	t.tagMgmt(cfg, desired, changes)
	data, err := proto.Marshal(desired)
	if err != nil {
		return nil, errors.New("cannot encode the plan")
	}
	hash := sha256.Sum256([]byte(raw))
	return &modelv1.WirelessPlan{Changes: changes, Opaque: append(hash[:], data...)}, nil
}

// decodePlan reads Opaque: the hash of the config that the plan was made from, and the desired config.
func decodePlan(opaque []byte) (hash [sha256.Size]byte, desired *modelv1.WirelessConfig, err error) {
	desired = &modelv1.WirelessConfig{}
	if len(opaque) < sha256.Size || proto.Unmarshal(opaque[sha256.Size:], desired) != nil {
		return hash, nil, errors.New("cannot read the plan") // without the data, it has passphrases
	}
	return [sha256.Size]byte(opaque), desired, nil
}

// tagMgmt tags the changes that can cut the way to the device. With management SSIDs (mgmt_wlan), these are the
// changes of the radio that carries such a WLAN and of each WLAN on it: hostapd runs all WLANs of a radio, so one bad
// WLAN can stop the others, and a changed WLAN is not rolled back. A removal cuts only its own WLAN. Without the option
// the way is not known, so it is each change of an existing WLAN or of a radio. In each case a radio that is the uplink
// of the device (station, mesh or ad-hoc) has management traffic. There, a new WLAN counts too: after the write, the
// driver looks only at access points. On other radios a new WLAN that stops the others is removed again.
//
// The way is also not known when a management SSID is not on an enabled WLAN of a radio that is on: after a rename in UniFi, the way goes over a
// WLAN that the option does not name. A WLAN that gets a management SSID can take over the clients of the way.
func (t *Target) tagMgmt(cfg uciConfig, desired *modelv1.WirelessConfig, changes []*modelv1.Change) {
	radios := map[string]bool{}  // wifi-device sections with management traffic
	uplinks := map[string]bool{} // those of them that are an uplink
	found := map[string]bool{}   // SSIDs of mgmt that a WLAN has, on a radio that is on
	for _, s := range cfg {
		if s.typ != "wifi-iface" || uciBool(s.get("disabled")) {
			continue
		}
		uplink := slices.Contains([]string{"sta", "mesh", "adhoc"}, s.get("mode"))
		ssid := s.get("ssid")
		if !uplink && !t.mgmt[ssid] {
			continue
		}
		for _, device := range s.opts["device"] {
			for _, name := range strings.Fields(device) {
				if dev := cfg.find(name); t.mgmt[ssid] && dev != nil && !uciBool(dev.get("disabled")) {
					found[ssid] = true
				}
				radios[name] = true
				uplinks[name] = uplinks[name] || uplink
			}
		}
	}
	unknown := t.mgmt == nil || len(found) < len(t.mgmt)
	if t.mgmt != nil && unknown {
		t.log.Warn("an SSID in mgmt_wlan is not on an enabled WLAN of a radio that is on, so each change that can cut Wi-Fi is held. " +
			"Correct the option, for example after a change of the SSID in UniFi")
	}
	ssids := map[diff.WlanKey]string{}
	for _, w := range desired.GetWlans() {
		ssids[diff.KeyOfWlan(w)] = w.GetSsid()
	}
	for _, c := range changes {
		radio := ""
		if i := int(c.GetRadio()); i >= 1 && i <= len(t.radios) {
			radio = t.radios[i-1]
		}
		carries := t.mgmt[cfg.find(wlanSection(radio, c.GetWlan())).get("ssid")] ||
			t.mgmt[ssids[diff.WlanKey{Radio: c.GetRadio(), ID: c.GetWlan()}]]
		var cuts bool
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE:
			cuts = carries || uplinks[radio]
		case modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE:
			cuts = unknown || carries
		case modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID, modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE, modelv1.ChangeKind_CHANGE_KIND_WLAN_VLAN,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION:
			cuts = unknown || carries || radios[radio]
		case modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE, modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL,
			modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH, modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER:
			cuts = unknown || radios[radio]
		case modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY: // the country is written to all radios
			cuts = unknown || len(radios) > 0
		}
		if cuts {
			c.Tags = append(c.Tags, diff.TagMgmtPath)
		}
	}
}
