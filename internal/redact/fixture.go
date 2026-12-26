// SPDX-License-Identifier: BSD-2-Clause

package redact

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"oddparts.dev/unifi-emu/inform"
)

// Fixture redacts inform payloads and controller replies for test fixtures, which can become public.
//
// It works with allow-lists. A value stays only when its key is in the list and the value has the form that this key
// must have, or when it is one of a few plain words such as "enabled" under a known key. Every other value becomes
// Mask, also each object with an unknown name. Identities (MAC and IP addresses, host names, port names, UUIDs, time zones,
// unknown field names, unknown parts of a key) become pseudonyms. The same identity gets the same pseudonym for the same salt.
type Fixture struct {
	salt  []byte
	check bool            // pseudonyms stay as they are
	addrs map[string]bool // the IPv4 addresses of the document
}

// NewFixture returns the Fixture for a recording. Every value counts as a real one, also a value that looks like a
// pseudonym. Keep the salt private: with it, an identity can be guessed from its pseudonym.
func NewFixture(salt []byte) *Fixture { return &Fixture{salt: bytes.Clone(salt)} }

// NewFixtureCheck returns a Fixture to check data that is already redacted: Map returns such data unchanged.
// Never use it on real data.
func NewFixtureCheck() *Fixture { return &Fixture{check: true} }

// The rules use the path of a value: the names of its parents and its own name with dots between them,
// without array indexes. For a line of system_cfg or mgmt_cfg the path is the key of the line.
var (
	// fixtureSecret finds a secret by a part of its key. It is checked before the other rules.
	fixtureSecret = regexp.MustCompile(`(?i)pass|psk|secret|token|cookie|cred|auth|cert|private|shadow|community|key|hash|signature|salt|licen|login|account|mail|phone|ssid`)
	// notSecret has the exceptions of fixtureSecret: the setting name that unibridge itself reports, a flag, and the
	// settings and states of Wi-Fi security that hold no key.
	notSecret = regexp.MustCompile(`^(commit_errors\.key|_default_key|` +
		`aaa\.\d+\.(wpa|wpa\.key\.\d+\.mgmt|wpa\.\d+\.pairwise|wpa\.group_rekey|wpa3\.(support|transition|ft\.status)|` +
		`hide_ssid|eapol_version|auth_cache|dynamic_vlan|sae\.psk\.\d+\.mac)|wireless\.\d+\.(authmode|hide_ssid)|` +
		`vap_table\.(bssid|sta_table\.authorized))$`)
	// ssidKeys hold a network name: it becomes a pseudonym, so that a recording keeps which WLANs are the same.
	ssidKeys = regexp.MustCompile(`^((aaa|wireless)\.\d+\.ssid|vap_table\.essid)$`)

	// plainWord is safe under a known key that is not secret and not freeText. Numbers are not: a PIN is a number too.
	plainWord = regexp.MustCompile(`^(true|false|enabled|disabled|on|off|auto|none|yes|no|any|all|unknown|default)$`)

	// freeText finds the keys whose value a person can choose. There, a plain word can be a user name.
	freeText = regexp.MustCompile(`(^|\.)(name|user|username|comment|value|server|shell|type)$`)

	// objects has the known objects. The names of the fields in other objects can be data, for example an SSID.
	objects = regexp.MustCompile(`^(outlet_table|if_table|ethernet_table|port_table(\.mac_table)?|commit_errors|switch_caps|udapi_version|sys_stats|` +
		`radio_table|radio_table_stats|vap_table(\.sta_table)?)$`)
	// fields has the known names at the top and in the objects.
	fields = words(`
		_default_key _type blocked_sta bootrom_version cfgversion cmd commit_errors default ethernet_table fw_caps hostname
		hw_caps if_table include_blocks inform_as_notif inform_url interval ip isolated key live_update locating mac mgmt_cfg
		model model_display notif_payload notif_reason port port_idx port_overrides port_table reboot_type request_id
		selfrun_beacon serial server_time_in_utc state switch_caps sys_stats system_cfg time udapi_caps udapi_version unit_id
		uplink uptime uri url version x_authkey
		aggregated_by anomalies autoneg bytes-r enable flowctrl_rx flowctrl_tx full_duplex ifname is_uplink jumbo lag_idx
		lag_member mac_table mac_table_count media name netmask num_port op_mode poe_caps poe_enable port_poe satisfaction
		speed speed_caps stp_pathcost stp_state time_delta up age static vlan message
		rx_broadcast rx_bytes rx_bytes-r rx_dropped rx_errors rx_multicast rx_packets
		tx_broadcast tx_bytes tx_bytes-r tx_dropped tx_errors tx_multicast tx_packets
		feature_caps igmp_snoop_caps max_aggregate_sessions max_mirror_sessions storm_control_caps stp_caps vlan_caps
		cpu mem_buffer mem_total mem_used
		source_interface outlet_table index
		wifi_caps country_code num_sta user-num_sta guest-num_sta radio_table radio_table_stats vap_table sta_table
		radio channel ht min_txpower max_txpower nss tx_power tx_power_mode radio_caps radio_caps2 antenna_gain
		builtin_antenna builtin_ant_gain cu_total cu_self_tx cu_self_rx noise essid bssid radio_name bw usage t id rssi
		signal tx_rate rx_rate idletime authorized ccq`)

	numberKeys = regexp.MustCompile(`^(` + strings.Join([]string{
		`interval`, `port`, `port_idx`, `unit_id`, `outlet_table\.index`, `time`, `uptime`, `state`, `(fw|hw|udapi)_caps`,
		`(if|port)_table\.(rx|tx)_(broadcast|bytes|dropped|errors|multicast|packets)(-r)?`, `(if|ethernet)_table\.num_port`, `if_table\.time_delta`,
		`(if|port)_table\.speed`,
		`port_table\.(anomalies|bytes-r|mac_table_count|poe_caps|port_idx|satisfaction|speed_caps|stp_pathcost)`,
		`port_table\.mac_table\.(age|uptime|vlan)`,
		`switch_caps\.((feature|igmp_snoop|storm_control|stp|vlan)_caps|max_(aggregate|mirror)_sessions)`,
		`sys_stats\.(cpu|mem_(buffer|total|used))`,
		// system_cfg.
		`switch\.(managementvlan|mtu|stp\.priority)`, `switch\.vlan\.\d+\.id`,
		`switch\.port\.\d+\.(pvid|speed|lag|mirror_port|egress_rate_limit_kbps)`, `syslog\.(level|remote\.port)`,
		`radio\.countrycode`,
		`radio\.\d+\.(acktimeout|antenna|antenna\.gain|channel|clksel|countrycode|cwm\.(enable|mode)|forbiasauto|freq|green_ap|txpower)`,
		`aaa\.\d+\.(dynamic_vlan|eapol_version|pmf\.mode|verbose|wpa|wpa\.group_rekey)`,
		`wireless\.\d+\.(authmode|beacon_rate|dtim_period|mcast\.enhance|mcastrate|mgmt_rate|minrate_data|pureg|puren)`,
		`bridge\.\d+\.fd`, `vlan\.\d+\.id`, `stamgr\.interval`, `stamgr\.\d+\.minrssi\.rssi`,
		// Wi-Fi fields of the inform.
		`wifi_caps`, `country_code`, `num_sta|user-num_sta|guest-num_sta`,
		`radio_table\.(channel|ht|min_txpower|max_txpower|nss|tx_power|radio_caps2?|antenna_gain|builtin_ant_gain)`,
		`radio_table_stats\.(channel|tx_power|num_sta|user-num_sta|guest-num_sta|cu_total|cu_self_tx|cu_self_rx|noise)`,
		`vap_table\.(channel|tx_power|bw|num_sta|ccq|(rx|tx)_(bytes|packets))`,
		`vap_table\.sta_table\.(rssi|signal|noise|channel|tx_rate|rx_rate|(rx|tx)_(bytes|packets)|uptime|idletime|state|ccq)`,
	}, "|") + `)$`)
	number = regexp.MustCompile(`^-?\d{1,6}$`)

	// textKeys has the form of the text that a key can have. It must be too strict rather than too loose.
	textKeys = []struct{ key, value *regexp.Regexp }{
		textKey(`_type|cmd`, `[a-z][a-z0-9_-]{0,31}`),
		textKey(`cfgversion`, `[0-9a-f]{1,16}|\?`),
		textKey(`server_time_in_utc`, `\d{10,16}`),
		textKey(`capability`, `(notif|fastapply-bg|notif-assoc-stat|,)+`),
		textKey(`selfrun_guest_mode`, `pass`),
		textKey(`model`, `[A-Z0-9-]{2,12}`),
		textKey(`model_display`, `(UniFi )?Switch [A-Za-z0-9 +-]{1,24}`),
		textKey(`version|udapi_version\.version|unifi\.version`, `v?\d{1,3}(\.\d{1,5}){1,3}`),
		textKey(`uplink|(if|ethernet)_table\.name|port_table\.ifname|(netconf|dhcpc)\.\d+\.devname|sshd\.\d+\.ifname`,
			`(eth|br|lo|switch|vlan)\d{0,4}(\.\d{1,4})?|br-trunk|`+wifiIf),
		// Wi-Fi: interfaces and security enums. They are needed to replay the parser.
		textKey(`(aaa|wireless|macacl)\.\d+\.devname|radio\.\d+\.(devname|phyname|virtual\.\d+\.devname)|wireless\.\d+\.parent|`+
			`(radio_table|radio_table_stats)\.name|vap_table\.(name|radio_name)`, wifiIf),
		textKey(`aaa\.\d+\.br\.devname|bridge\.\d+\.devname`, `br\d{1,2}(\.\d{1,4})?|br-trunk`),
		textKey(`bridge\.\d+\.port\.\d+\.devname|vlan\.\d+\.devname`, `eth\d(\.\d{1,4})?|`+wifiIf),
		textKey(`radio\.\d+\.ieee_mode`, `11[a-z]{1,8}(20|40|80|160)(plus|minus|\+|-)?`),
		textKey(`radio\.\d+\.txpower_mode|radio_table\.tx_power_mode`, `auto|custom|low|medium|high|disabled`),
		textKey(`aaa\.\d+\.wpa\.key\.\d+\.mgmt`, `(`+akm+`)( (`+akm+`))*`),
		textKey(`aaa\.\d+\.wpa\.\d+\.pairwise`, `(CCMP|TKIP|GCMP)( (CCMP|TKIP|GCMP))*`),
		textKey(`aaa\.\d+\.pmf\.cipher`, `AES-128-CMAC|BIP-GMAC-256`),
		textKey(`wireless\.\d+\.mac_acl\.policy|macacl\.\d+\.acl\.policy`, `allow|deny`),
		textKey(`(radio|wireless)\.\d+(\.virtual\.\d+)?\.mode`, `master|managed|monitor|sta`),
		textKey(`wireless\.\d+\.usage|vap_table\.usage`, `user|guest`),
		textKey(`wireless\.\d+\.schedule_(sun|mon|tue|wed|thu|fri|sat)`, `\d{4}-\d{4}(,\d{4}-\d{4}){0,8}`),
		textKey(`(radio_table|radio_table_stats|vap_table)\.radio|stamgr\.\d+\.radio`, `ng|na|6e`),
		textKey(`vap_table\.state`, `RUN|INIT`),
		textKey(`vap_table\.t`, `vap`),
		textKey(`source_interface`, `if!(eth|br|lo|switch|vlan)\d{0,4}(\.\d{1,4})?`),
		textKey(`port_table\.media`, `[A-Z0-9+]{2,8}`),
		textKey(`port_table\.op_mode|switch\.port\.\d+\.opmode`, `switch|mirror|aggregate`),
		textKey(`port_table\.stp_state`, `disabled|blocking|listening|learning|forwarding`),
		textKey(`use_aes_gcm`, `1|t|T|TRUE|true|True|0|f|F|FALSE|false|False`), // strconv.ParseBool, as in the session
		// All the fixed messages of internal/class and internal/core. A message of a driver can have any text, so it is masked.
		textKey(`commit_errors\.message`, strings.Join([]string{
			`invalid (value|VLAN id)`,
			`VLAN id \d{1,6} is listed twice`,
			`VLAN id \d{1,6} is above the device limit \d{1,6}`,
			`more than \d{1,6} VLANs; the device supports at most \d{1,6}`,
			`VLAN \d{1,6} is not in the VLAN table`,
			`VLAN is not in the accepted VLAN table`,
			`port is outside the model profile`,
			`(VLANs are |(PVID|disabling a port|forcing speed or duplex|link aggregation|port mirroring|changing the management VLAN) is )?not supported by this device`,
			`a forced speed needs a positive speed value`,
			`aggregate port without a valid aggregate id`,
			`an aggregate needs at least two ports`,
			`an aggregate with a protected port is not applied`,
			`a mirror session with a protected port is not applied`,
			`blocking all VLANs on a port is not supported by this device; the port keeps its VLANs( \(a disabled port stays disabled\), disable it instead)?`,
			`removing VLAN 1 from a port is not supported by this device; the port keeps it( \(a disabled port stays disabled\), disable the port instead)?`,
			`the port is disabled and stays disabled, because it can have a VLAN that UniFi does not have; enable it as a normal port first, then add it to the aggregate`,
			`the port is disabled and stays disabled, because this device cannot remove the VLANs of a mirror port; enable it as a normal port first, then make it a mirror port`,
			`the port is disabled and stays disabled, because this push cannot set its VLANs; see the other errors of this port`,
			`tagging VLAN 1 on a port is not supported by this device; the port keeps it untagged`,
			`a port without a native network is not supported by this device; untagged frames can still get into the last native network of the port, set an unused network as the native one instead`,
			`only one mirror session is supported`,
			`mirror destination without a source port`,
			`a port cannot mirror itself`,
			`source port \d{1,6} does not exist on the device`,
			`protected port: configuration is not applied`,
			`this target has no switch support`,
			`this target cannot change the management VLAN \(requested \d{1,6}\)`,
			`not changed, because the port settings of the same push were refused`,
			`changing the management VLAN is not supported by this device`,
			// Wi-Fi.
			`band steering is not supported`, `minimum RSSI is not supported`, `load balancing is not supported`,
			`Wi-Fi is not on in this push, all WLANs are removed`,
			`the change failed, the WLAN is removed`,
			`the push has no Wi-Fi settings, unibridge does not change the Wi-Fi`,
			`the device cannot (turn the radio off|set the TX power|change the country|use channel \d{1,4})`,
			`the radio cannot do a width of \d{1,4} MHz(, it uses \d{1,4} MHz)?`,
			`channel \d{1,4} cannot take a width of \d{1,4} MHz(, it uses \d{1,4} MHz)?`,
			`the TX power range of the radio is not known`, `the radios have different countries`, `unknown country code`,
		}, "|")),
		textKey(`switch\.vlan\.\d+\.(port\.\d+\.)?mode`, `tagged|untagged|exclude`),
		textKey(`switch\.port\.\d+\.duplex`, `full|half`),
		textKey(`switch\.port\.\d+\.dot1x\.mode`, `auto|force_authorized|force_unauthorized|mac_based|multi_host`),
	}
	nameKeys = regexp.MustCompile(`^(hostname|serial|port_table\.name|switch\.port\.\d+\.name)$`)
	zoneKeys = regexp.MustCompile(`^(system|locale)\.timezone$`)
	hostKeys = regexp.MustCompile(`^(ntpclient\.\d+\.server|syslog\.remote\.ip)$`)
	urlKeys  = regexp.MustCompile(`^(inform_url|mgmt_url|stun_url|uri|url)$`)
	idKeys   = regexp.MustCompile(`^(request_id|unifi\.(anonymous_controller_id|anonymous_site_id|reporterid|siteid)|` +
		`(aaa|wireless)\.\d+\.id|vap_table\.id)$`)

	cfgIndex   = regexp.MustCompile(`^\d{1,3}$`)
	cfgNumber  = regexp.MustCompile(`^\d{1,3}([^0-9A-Za-z]|$)`) // a part that can belong to an address: 44, 44/24 or 44:80
	cfgPrefix  = regexp.MustCompile(`^\d{1,3}/`)                // the end of an address with a prefix length
	cfgComment = regexp.MustCompile(`^# (unifi|system|users|vlan|bridge|netconf|dhcpc|route|resolv|switch|syslog|sshd|ntpclient|misc)$`)
)

// cfgKeys has the known keys of system_cfg and mgmt_cfg, and N is an index. A word is known only in its position: in
// another one it can be data, for example the name of a user.
var cfgKeys = cfgTree(`
	authkey capability cfgversion led_enabled mgmt_url report_crash selfrun_guest_mode stun_url use_aes_gcm
	bridge.status vlan.status route.status locale.timezone system.timezone system.analytics.status
	dhcpc.status dhcpc.N.devname|status
	netconf.status netconf.N.autoip.status netconf.N.devname|ip|netmask|promisc|status|up
	ntpclient.status ntpclient.N.server|status
	outlet.N.relay_state power.N.secret
	resolv.status resolv.nameserver.N.ip|status
	sshd.status sshd.N.ifname|status sshd.auth.passwd sshd.auth.key.N.comment|status|type|value
	switch.acl.ip.N.name
	switch.dhcp_server|jumboframes|managementvlan|mtu|routing_enabled
	switch.dhcp_snoop|power_source|snmp.status
	switch.dot1x.dynvlan|status
	switch.multicast.flood_known_protocols|forward_unknown_multicast
	switch.port.N.autoneg|duplex|egress_rate_limit_kbps|fec|isolation|keepalive|lag|ld_mode|mirror_port|name|opmode|pvid|speed|status
	switch.port.N.dot1x.mode
	switch.port.N.lldpmed.opmode|topology_notify
	switch.port.N.port-security.mac.N
	switch.port.N.stormctrl.bcast|mcast|status|type|ucast
	switch.port.N.stp.bpdu_guard|edge|port_mode
	switch.routing_interface.N.id|ip|vlan
	switch.stp.priority|status|version
	switch.vlan.N.id|igmp_fastleave|igmp_querier_status|igmp_snooping|mode|status
	switch.vlan.N.port.N.mode
	switch.wevent.idp|key|mcip
	syslog.level|status syslog.remote.ip|port|status
	unifi.anonymous_controller_id|anonymous_site_id|idp|key|mcip|reporterid|siteid|version
	unifi.feature.always_send_crash_logs
	users.status users.N.name|password|shell|status
	radio.status|countrycode|outdoor|lowpfmode
	radio.N.acktimeout|acsdfs|antenna|blklst|channel|clksel|countrycode|devname|forbiasauto|freq|green_ap|ieee_mode|mode|phyname
	radio.N.rfscan|status|txpower|txpower_mode
	radio.N.ack.auto radio.N.ampdu.status radio.N.antenna.gain radio.N.cwm.enable|mode radio.N.rate.auto|mcs
	radio.N.bcmc_l2_filter|bgscan|hard_noisefloor.status radio.N.virtual.N.devname|mode|status
	aaa.status
	aaa.N.auth_cache|bss_transition|country_beacon|devname|driver|dynamic_vlan|eapol_version|hide_ssid|iapp_key|id|is_guest
	aaa.N.p2p|p2p_cross_connect|proxy_arp|ssid|status|tdls_prohibit|verbose|wpa
	aaa.N.11k|ft|hs20.status aaa.N.br.devname aaa.N.pmf.cipher|mode|status
	aaa.N.radius.auth.N.ip|port|secret aaa.N.radius.macacl.status aaa.N.sae.psk.N.mac|psk
	aaa.N.wpa.group_rekey|psk aaa.N.wpa.key.N.mgmt aaa.N.wpa.N.pairwise
	aaa.N.wpa3.support|transition aaa.N.wpa3.ft.status
	wireless.status
	wireless.N.addmtikie|advertise_ap_name|authmode|autowds|beacon_rate|devname|dtim_period|element_adopt|hide_ssid|id
	wireless.N.is_guest|l2_isolation|mcastrate|mgmt_rate|minrate_data|mode|no2ghz_oui|parent|pureg|puren|schedule_enabled
	wireless.N.security|ssid|status|uapsd|usage|vport|vwire|wds|wmm
	wireless.N.schedule_sun|schedule_mon|schedule_tue|schedule_wed|schedule_thu|schedule_fri|schedule_sat
	wireless.N.mac_acl.policy|status wireless.N.mcast.enhance wireless.N.minrate_cck_rates.status
	wireless.N.multicast.inspect
	bridge.N.devname|fd bridge.N.stp.status bridge.N.port.N.devname vlan.N.devname|id
	macacl.status macacl.N.devname|status macacl.N.acl.policy|status macacl.N.acl.N.mac|status|type
	bandsteering.status mesh.status connectivity.status switch.status
	stamgr.status|interval stamgr.N.radio|status stamgr.N.loadbalance.status stamgr.N.minrssi.rssi|status`)

type cfgNode struct {
	words map[string]*cfgNode
	index *cfgNode // the parts that can follow an index
}

func cfgTree(s string) *cfgNode {
	root := &cfgNode{}
	for _, key := range strings.Fields(s) {
		nodes := []*cfgNode{root}
		for part := range strings.SplitSeq(key, ".") {
			var next []*cfgNode
			for _, n := range nodes {
				if part == "N" {
					if n.index == nil {
						n.index = &cfgNode{}
					}
					next = append(next, n.index)
					continue
				}
				for w := range strings.SplitSeq(part, "|") {
					if n.words == nil {
						n.words = map[string]*cfgNode{}
					}
					if n.words[w] == nil {
						n.words[w] = &cfgNode{}
					}
					next = append(next, n.words[w])
				}
			}
			nodes = next
		}
	}
	return root
}

// known returns how many parts at the start of a key can stay. When the end of a key is not known, a word before it can be
// data too: in users.status.password, status is a user name. Then only the first part stays, and all parts up to an index.
// A number next to another number is not an index: they can be an address.
func (n *cfgNode) known(parts []string) int {
	keep := 0
	for i, p := range parts {
		next := n.words[p]
		if next == nil && (p == "*" || cfgIndex.MatchString(p) && (i == 0 || !cfgIndex.MatchString(parts[i-1])) &&
			(i+1 == len(parts) || !cfgNumber.MatchString(parts[i+1]) || macRe.MatchString(parts[i+1]))) {
			if next = n.index; next != nil {
				keep = i + 1
			}
		}
		if next == nil {
			return keep
		}
		n, keep = next, max(keep, 1)
	}
	return len(parts)
}

func textKey(key, value string) (r struct{ key, value *regexp.Regexp }) {
	r.key, r.value = regexp.MustCompile(`^(`+key+`)$`), regexp.MustCompile(`^(`+value+`)$`)
	return r
}

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

const (
	wifiIf = `(ra|rai|rax|ath|wifi)\d{1,2}` // a Wi-Fi interface
	akm    = `(WPA|FT)-(PSK|EAP)(-SHA256)?|SAE|OWE`
)

// wlanMessage is a commit error of one WLAN: the fixed texts of internal/class and of diff.ValidateWireless, after the
// quoted SSID.
var wlanMessage = regexp.MustCompile(`^WLAN ("(?:[^"\\]|\\.)*"): ((` + strings.Join([]string{
	`its settings do not fit together`, `the device has no radio for it`, `its radio is off in UniFi, and the device cannot turn the radio off`, `WPA-Enterprise is not supported`,
	`the guest portal is not supported`, `a WLAN schedule is not supported`, `the MAC address filter is not supported`,
	`private pre-shared keys are not supported`, `fast roaming \(802\.11r\) is not supported`, `Hotspot 2\.0 is not supported`,
	`wireless uplink and mesh are not supported`, `dynamic VLAN is not supported`, `its usage is not supported`,
	`it has a (security )?setting that unibridge does not know`, `its security settings are not supported`,
	`only the CCMP cipher is supported`, `its VLAN cannot be read from the network bridges`,
	`the device cannot (hide a WLAN|isolate clients|put a WLAN into a VLAN|do WPA3)`,
	`the device has no network for (untagged traffic|VLAN \d{1,4})`, `VLAN \d{1,6} is not 0 to 4094`,
	`the SSID must have 1 to 32 bytes and no control characters`, `the passphrase must have 8 to 63 printable ASCII characters`,
	`the id must have 1 to 32 letters, digits, - or _`, `an open WLAN cannot have a passphrase`, `unknown security`, `the radio can have \d{1,3} WLANs`,
}, "|") + `), the WLAN is not created|(` + strings.Join([]string{
	`802\.11k`, `turning off BSS transition`, `the country beacon`, `Wi-Fi Direct`, `Wi-Fi Direct cross connect`,
	`this management frame cipher`, `proxy ARP`, `blocking TDLS`, `addmtikie`, `AP name advertisement`,
	`multicast enhancement`, `moving fast devices to 5 GHz`, `802\.11n only`, `U-APSD`, `vport`, `turning off WMM`,
	`multicast filtering`, `optional management frame protection`, `a minimum data rate`,
}, "|") + `) is not supported, the WLAN works without it)$`)

// The forms of the identities, and of the pseudonyms that replace them.
var (
	macRe  = regexp.MustCompile(`(?i)^([0-9a-f]{2}(:[0-9a-f]{2}){5}|[0-9a-f]{2}(-[0-9a-f]{2}){5}|[0-9a-f]{4}(\.[0-9a-f]{4}){2}|[0-9a-f]{12})$`)
	uuidRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

	numberRun = regexp.MustCompile(`\d+(\.\d+)*`)

	defaultName = regexp.MustCompile(`^Port \d{1,3}$`)
	// publicHost has no pool of a region or a country: it shows where the console is.
	publicHost = regexp.MustCompile(`^(localhost|(\d\.)?((ubnt|debian|fedora|centos)\.)?pool\.ntp\.org)$`)
	// publicZone does not show where the console is.
	publicZone = regexp.MustCompile(`^UTC0?$`)
	pseudonym  = regexp.MustCompile(`^((name|id)-[0-9a-f]{8}|host-[0-9a-f]{8}\.invalid|00000000-0000-4000-8000-[0-9a-f]{12})$`)

	pseudoIPv4 = netip.MustParsePrefix("198.18.0.0/15") // RFC 2544, never routed
	pseudoIPv6 = netip.MustParsePrefix("2001:db8::/32") // RFC 3849
)

// DefaultKeyMask replaces the inform key that all devices have before the adoption. That key is public, and a reply that has it
// does not adopt the device.
const DefaultKeyMask = "[default key]"

const (
	pseudoMAC  = "020000"
	pseudoUUID = "00000000-0000-4000-8000-"
)

// Map returns a redacted copy of m. m comes from encoding/json, with or without UseNumber.
func (f *Fixture) Map(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	g := *f // more than one goroutine can use f
	g.addrs = map[string]bool{}
	addAddrs(g.addrs, m)
	return g.object(m, "")
}

func isSecretPath(path string) bool {
	return !notSecret.MatchString(path) && (fixtureSecret.MatchString(path) || SecretKey(path))
}

func (f *Fixture) object(m map[string]any, path string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		p := k
		if path != "" {
			p = path + "." + k
		}
		if !fields[k] {
			// The value of an unknown field is masked, whatever it is.
			out[f.ident("id", k)] = Mask
			continue
		}
		out[k] = f.value(v, p)
	}
	return out
}

func (f *Fixture) value(v any, path string) any {
	switch x := v.(type) {
	case nil:
		return v
	case bool:
		if !isSecretPath(path) {
			return v
		}
	case map[string]any:
		if objects.MatchString(path) {
			return f.object(x, path)
		}
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = f.value(e, path)
		}
		return out
	case json.Number, float64:
		if numberKeys.MatchString(path) && !isSecretPath(path) {
			return v
		}
	case string:
		switch path {
		case "system_cfg", "mgmt_cfg":
			return f.cfg(x)
		case "blocked_sta":
			return f.macs(x)
		case "commit_errors.key":
			return f.cfgKey(x)
		}
		return f.leaf(x, path)
	}
	return Mask
}

// cfg redacts key=value lines. A line of an unknown form is masked: it can be a part of a certificate.
func (f *Fixture) cfg(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		switch {
		case line == "", cfgComment.MatchString(line):
			lines[i] = line
		case ok && strings.ContainsAny(k, "._") && !strings.ContainsAny(k, " \t"), ok && cfgKeys.words[k] != nil,
			ok && f.check && pseudonym.MatchString(k):
			if key := f.cfgKey(k); key == k {
				lines[i] = k + "=" + f.leaf(v, k)
			} else {
				lines[i] = key + "=" + Mask // an unknown key: its value is masked, whatever it is
			}
		default:
			lines[i] = Mask
		}
	}
	return strings.Join(lines, "\n")
}

// cfgKey keeps the known start of a key. The other parts become pseudonyms.
func (f *Fixture) cfgKey(s string) string {
	parts := strings.Split(s, ".")
	i := cfgKeys.known(parts)
	out := slices.Clone(parts[:i])
	for i < len(parts) {
		if i+3 <= len(parts) {
			if m := strings.Join(parts[i:i+3], "."); macRe.MatchString(m) { // 0011.2233.4455
				out = append(out, f.mac(m))
				i += 3
				continue
			}
		}
		n := 0
		for i+n < len(parts) && cfgIndex.MatchString(parts[i+n]) {
			n++
		}
		if j := i + n; n >= 3 && j < len(parts) && cfgPrefix.MatchString(parts[j]) {
			// The address ends in the next part, so the first 4 numbers can be an index and only a part of the address.
			out = append(out, f.pseudo("id", strings.Join(parts[i:j+1], ".")))
			i = j + 1
			continue
		}
		if n >= 4 {
			out = append(out, f.numbers(parts[i:i+n])...)
			i += n
			continue
		}
		out = append(out, f.ident("id", parts[i]))
		i++
	}
	return strings.Join(out, ".")
}

// numbers redacts 4 or more adjacent numbers of a key. 4 are an IPv4 address. With more, an index is before or after the
// address, and the key does not show where. Then only an address that is also in another place of the same document
// counts. Without one, all the numbers together become the pseudonym of a text: a wrong address would be worse.
func (f *Fixture) numbers(parts []string) []string {
	at := -1
	for i := 0; i+4 <= len(parts); i++ {
		if len(parts) == 4 || f.addrs[strings.Join(parts[i:i+4], ".")] {
			if at >= 0 {
				return []string{f.pseudo("id", strings.Join(parts, "."))}
			}
			at = i
		}
	}
	if at < 0 {
		return []string{f.pseudo("id", strings.Join(parts, "."))}
	}
	var out []string
	if at > 0 {
		out = append(out, f.pseudo("id", strings.Join(parts[:at], ".")))
	}
	out = append(out, f.keyAddr(strings.Join(parts[at:at+4], ".")))
	if at+4 < len(parts) {
		out = append(out, f.pseudo("id", strings.Join(parts[at+4:], ".")))
	}
	return out
}

// keyAddr returns the pseudonym of 4 numbers of a key. Here, an address without an identity gets one too: 224.203.0.113 can
// also be the index 224 and a part of a real address.
func (f *Fixture) keyAddr(s string) string {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return f.pseudo("id", s)
	}
	if f.check && pseudoIPv4.Contains(a) {
		return s
	}
	return f.pseudoAddr(a)
}

// addAddrs finds the IPv4 addresses in the texts and in the names of v that have no other number next to them.
func addAddrs(addrs map[string]bool, v any) {
	switch x := v.(type) {
	case string:
		for _, s := range numberRun.FindAllString(x, -1) {
			if a, err := netip.ParseAddr(s); err == nil && a.Is4() {
				addrs[s] = true
			}
		}
	case []any:
		for _, e := range x {
			addAddrs(addrs, e)
		}
	case map[string]any:
		for k, e := range x {
			addAddrs(addrs, k)
			addAddrs(addrs, e)
		}
	}
}

// macs redacts the client block list: MAC addresses with white space or commas between them.
func (f *Fixture) macs(s string) string {
	list := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r <= ' ' })
	for i, m := range list {
		if macRe.MatchString(m) {
			list[i] = f.mac(m)
		} else {
			list[i] = Mask
		}
	}
	return strings.Join(list, "\n")
}

// leaf redacts one string value.
func (f *Fixture) leaf(s, path string) string {
	switch {
	case s == "" || s == Mask:
		return s
	case (path == "key" || path == "authkey") && (s == inform.DefaultKey || f.check && s == DefaultKeyMask):
		return DefaultKeyMask
	case ssidKeys.MatchString(path):
		return f.pseudo("name", s)
	case path == "commit_errors.message" && wlanMessage.MatchString(s):
		m := wlanMessage.FindStringSubmatch(s)
		ssid, err := strconv.Unquote(m[1])
		if err != nil {
			return Mask
		}
		return "WLAN " + strconv.Quote(f.pseudo("name", ssid)) + ": " + m[2]
	case isSecretPath(path):
		return Mask
	case idKeys.MatchString(path):
		return f.ident("id", s)
	case nameKeys.MatchString(path):
		if defaultName.MatchString(s) {
			return s
		}
		return f.ident("name", s)
	case zoneKeys.MatchString(path):
		// It shows the region. A pseudonym is enough for the replay: it compares the time zone only with the one before.
		if publicZone.MatchString(s) {
			return s
		}
		return f.pseudo("id", s)
	case hostKeys.MatchString(path):
		return f.host(s)
	case urlKeys.MatchString(path):
		return f.url(s)
	case plainWord.MatchString(s) && !freeText.MatchString(path), numberKeys.MatchString(path) && number.MatchString(s):
		return s
	}
	if ip, ok := f.ip(s); ok {
		return ip
	}
	for _, t := range textKeys {
		if t.key.MatchString(path) {
			if t.value.MatchString(s) {
				return s
			}
			return Mask
		}
	}
	if macRe.MatchString(s) {
		return f.mac(s)
	}
	return Mask
}

func (f *Fixture) host(s string) string {
	if ip, ok := f.ip(s); ok {
		return ip
	}
	if publicHost.MatchString(s) || f.check && pseudonym.MatchString(s) {
		return s
	}
	return f.pseudo("host", s) + ".invalid"
}

// url keeps the scheme, the port and the known parts of the path.
func (f *Fixture) url(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return Mask
	}
	switch u.Scheme {
	case "http", "https", "stun", "stuns":
	default:
		return Mask
	}
	host := f.host(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" {
		host += ":" + p
	}
	parts := strings.Split(u.Path, "/")
	for i, p := range parts {
		switch p {
		case "", "inform", "manage", "site", "default":
		default:
			parts[i] = f.ident("id", p)
		}
	}
	return u.Scheme + "://" + host + strings.Join(parts, "/")
}

// ---- pseudonyms ----

func (f *Fixture) sum(kind, id string) []byte {
	h := hmac.New(sha256.New, f.salt)
	h.Write([]byte(kind + "\x00" + id))
	return h.Sum(nil)
}

// ident returns the pseudonym of an identity of any form. An address or a UUID gets the same one everywhere, also in
// the name of a field.
func (f *Fixture) ident(kind, s string) string {
	if ip, ok := f.ip(s); ok {
		return ip
	}
	switch {
	case macRe.MatchString(s):
		return f.mac(s)
	case uuidRe.MatchString(s):
		return f.uuid(s)
	}
	return f.pseudo(kind, s)
}

// pseudo returns the pseudonym of a text. The kind is only a prefix: the same text has the same digits in each kind.
func (f *Fixture) pseudo(kind, s string) string {
	if s == Mask || f.check && pseudonym.MatchString(s) {
		return s
	}
	return kind + "-" + hex.EncodeToString(f.sum("text", s)[:4])
}

func (f *Fixture) uuid(s string) string {
	if f.check && pseudonym.MatchString(s) {
		return s
	}
	return pseudoUUID + hex.EncodeToString(f.sum("uuid", strings.ToLower(s))[:6])
}

// mac returns the pseudonym of a MAC address in the same form (separators and case).
func (f *Fixture) mac(s string) string {
	digits := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(s))
	if digits == "000000000000" || digits == "ffffffffffff" || f.check && strings.HasPrefix(digits, pseudoMAC) {
		return s
	}
	id := pseudoMAC + hex.EncodeToString(f.sum("mac", digits)[:3])
	if s != strings.ToLower(s) {
		id = strings.ToUpper(id)
	}
	var b strings.Builder
	for _, c := range s {
		if strings.ContainsRune(":-.", c) {
			b.WriteRune(c)
		} else {
			b.WriteByte(id[0])
			id = id[1:]
		}
	}
	return b.String()
}

// ip returns the pseudonym of an IP address, and false when s is none. Addresses without an identity (loopback,
// IPv4 multicast, netmasks) stay. An IPv6 multicast address can have a part of a MAC address or a prefix.
func (f *Fixture) ip(s string) (string, bool) {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return "", false
	}
	a = a.Unmap()
	if a.IsUnspecified() || a.IsLoopback() || a.Is4() && (a.IsMulticast() || a.As4()[0] == 255) ||
		f.check && (pseudoIPv4.Contains(a) || pseudoIPv6.Contains(a)) {
		return s, true
	}
	return f.pseudoAddr(a), true
}

func (f *Fixture) pseudoAddr(a netip.Addr) string {
	sum := f.sum("ip", a.String())
	if a.Is4() {
		return netip.AddrFrom4([4]byte{198, 18 | sum[0]&1, sum[1], sum[2]}).String()
	}
	b := pseudoIPv6.Addr().As16()
	copy(b[12:], sum)
	return netip.AddrFrom16(b).String()
}
