// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// boardFile is what the driver needs from /etc/board.json.
type boardFile struct {
	Model struct {
		Name string `json:"name"`
	} `json:"model"`
	Wlan map[string]struct {
		Path string `json:"path"`
		Info struct {
			Bands map[string]struct {
				Modes []string `json:"modes"`
			} `json:"bands"`
		} `json:"info"`
	} `json:"wlan"`
}

// board reads /etc/board.json. A missing or bad file gives an empty one: the driver then uses its defaults.
func (t *Target) board() boardFile {
	var b boardFile
	if data, err := os.ReadFile(t.path("/etc/board.json")); err == nil {
		if err := json.Unmarshal(data, &b); err != nil {
			t.log.Warn("cannot read /etc/board.json", "error", err)
		}
	}
	return b
}

const sysPhy = "/sys/class/ieee80211"

// phys are the names of the radios of the kernel, in the order of their numbers.
func (t *Target) phys() []string {
	entries, err := os.ReadDir(t.path(sysPhy))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	slices.SortFunc(out, func(a, b string) int { // phy2 before phy10
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	return out
}

// devicePath is the hardware path of a phy as in `option path`, or "".
func (t *Target) devicePath(phy string) string {
	p, err := filepath.EvalSymlinks(t.path(sysPhy + "/" + phy + "/device"))
	if err != nil {
		return ""
	}
	_, after, _ := strings.Cut(filepath.ToSlash(p), "/sys/devices/")
	return after
}

// phy finds the hardware of a wifi-device section, or "".
func (t *Target) phy(dev *section, board boardFile) string {
	phys := t.phys()
	if p := dev.get("phy"); slices.Contains(phys, p) {
		return p
	}
	if path := dev.get("path"); path != "" {
		// "path+1" is the second phy of the same hardware.
		base, n, _ := strings.Cut(path, "+")
		index, _ := strconv.Atoi(n)
		var found []string
		for _, p := range phys {
			if t.devicePath(p) == base {
				found = append(found, p)
			}
		}
		if index >= 0 && index < len(found) {
			return found[index]
		}
		for _, p := range slices.Sorted(maps.Keys(board.Wlan)) {
			if board.Wlan[p].Path == path && slices.Contains(phys, p) {
				return p
			}
		}
	}
	if mac := dev.get("macaddr"); mac != "" {
		for _, p := range phys {
			if strings.EqualFold(t.readLine(sysPhy+"/"+p+"/macaddress"), mac) {
				return p
			}
		}
	}
	return ""
}

func bandOf(dev *section) modelv1.WifiBand {
	switch dev.get("band") {
	case "2g":
		return modelv1.WifiBand_WIFI_BAND_2G4
	case "5g":
		return modelv1.WifiBand_WIFI_BAND_5G
	case "6g":
		return modelv1.WifiBand_WIFI_BAND_6G
	}
	switch dev.get("hwmode") { // old configs
	case "11a":
		return modelv1.WifiBand_WIFI_BAND_5G
	case "11g", "11b":
		return modelv1.WifiBand_WIFI_BAND_2G4
	}
	return modelv1.WifiBand_WIFI_BAND_UNSPECIFIED
}

var htmodeRe = regexp.MustCompile(`^(HT|VHT|HE|EHT)([0-9]+)`)

// htmode splits an htmode into the generation and the channel width. NOHT and an empty value have no generation and 20 MHz.
func htmode(v string) (generation string, width int32) {
	m := htmodeRe.FindStringSubmatch(v)
	if m == nil {
		return "", 20
	}
	return m[1], atoi32(m[2])
}

var boardBands = map[modelv1.WifiBand]string{
	modelv1.WifiBand_WIFI_BAND_2G4: "2G", modelv1.WifiBand_WIFI_BAND_5G: "5G", modelv1.WifiBand_WIFI_BAND_6G: "6G",
}

// widths are the channel widths of the generation that the radio uses now. modes are those of board.json.
func widths(generation string, band modelv1.WifiBand, modes []string) []int32 {
	if generation == "" {
		return []int32{20}
	}
	var out []int32
	for _, mode := range modes {
		if g, w := htmode(mode); g == generation && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	switch {
	case len(out) > 0:
		slices.Sort(out)
		return out
	case generation == "HT" || band == modelv1.WifiBand_WIFI_BAND_2G4:
		return []int32{20, 40}
	default:
		return []int32{20, 40, 80}
	}
}

var (
	bandHeader = regexp.MustCompile(`(?m)^\s*Band \d+:`)
	channelRe  = regexp.MustCompile(`\* (\d+)(?:\.\d+)? MHz \[\d+\] \((\d+)(?:\.\d+)? dBm\)`)
	streamsRe  = regexp.MustCompile(`(\d+) streams: MCS`)
	htStreamRe = regexp.MustCompile(`HT TX/RX MCS rate indexes supported: 0-(\d+)`)
)

func freqBand(mhz int) modelv1.WifiBand {
	switch {
	case mhz < 3000:
		return modelv1.WifiBand_WIFI_BAND_2G4
	case mhz < 5925:
		return modelv1.WifiBand_WIFI_BAND_5G
	default:
		return modelv1.WifiBand_WIFI_BAND_6G
	}
}

// phyFacts reads the highest TX power of an enabled channel of the band and the number of streams from `iw phy info`.
func phyFacts(out string, band modelv1.WifiBand) (maxDbm, nss int32) {
	for _, block := range bandHeader.Split(out, -1) {
		found := false
		for _, m := range channelRe.FindAllStringSubmatch(block, -1) { // a disabled channel has no power
			mhz, _ := strconv.Atoi(m[1])
			if freqBand(mhz) == band {
				maxDbm, found = max(maxDbm, atoi32(m[2])), true
			}
		}
		if !found {
			continue
		}
		if m := htStreamRe.FindStringSubmatch(block); m != nil {
			nss = max(nss, (atoi32(m[1])+1)/8)
		}
		for _, m := range streamsRe.FindAllStringSubmatch(block, -1) {
			nss = max(nss, atoi32(m[1]))
		}
	}
	return maxDbm, nss
}

// The limits of the driver. OpenWrt does not report them in a form that is the same on all hardware.
const (
	maxWlansPerRadio = 8
	minTxPowerDbm    = 1
)

// info reads the radios and the capabilities. It fails when the hardware of a radio does not answer: a default value
// would refuse a good config.
func (t *Target) info(ctx context.Context, cfg uciConfig) (*modelv1.WirelessInfo, error) {
	board := t.board()
	info := &modelv1.WirelessInfo{Caps: &modelv1.WirelessCapabilities{
		MaxWlansPerRadio: maxWlansPerRadio, Wpa3: t.wpa3, Vlan: true, VlanIds: slices.Sorted(maps.Keys(t.networks)),
		Hidden: true, ClientIsolation: true, Channel: true, Width: true, TxPower: true, RadioEnable: true,
		Country: true, ClientCounters: true,
	}}
	for i, name := range t.radios {
		dev := cfg.find(name)
		if dev == nil {
			return nil, fmt.Errorf("the Wi-Fi config has no radio %s any more", name)
		}
		phy := t.phy(dev, board)
		if phy == "" {
			return nil, fmt.Errorf("no Wi-Fi hardware found for radio %s", name)
		}
		out, err := t.run(ctx, "", "iw", "phy", phy, "info")
		if err != nil {
			return nil, err
		}
		band := bandOf(dev)
		entry := board.Wlan[phy]
		if path := dev.get("path"); path != "" {
			for _, e := range board.Wlan {
				if e.Path == path {
					entry = e
				}
			}
		}
		generation, _ := htmode(dev.get("htmode"))
		maxDbm, nss := phyFacts(string(out), band)
		info.Radios = append(info.Radios, &modelv1.RadioInfo{
			Index: int32(i + 1), Name: name, Band: band, WidthsMhz: widths(generation, band, entry.Info.Bands[boardBands[band]].Modes),
			MinTxPowerDbm: minTxPowerDbm, MaxTxPowerDbm: max(maxDbm, minTxPowerDbm), Nss: nss,
		})
	}
	return info, nil
}

// WirelessInfo returns the radios and the capabilities.
func (t *Target) WirelessInfo(ctx context.Context, unit int32) (*modelv1.WirelessInfo, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	cfg, _, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, fmt.Errorf("openwrt wireless info: %w", err)
	}
	info, err := t.info(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("openwrt wireless info: %w", err)
	}
	return info, nil
}
