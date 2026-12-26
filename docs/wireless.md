# Wireless units (experimental)

A unit with a UniFi access point model is a wireless unit. The controller adopts it as an access point, pushes the WLANs
and radio settings, and unibridge applies them through a driver with the wireless facet.

> **Experimental.** Nobody has tested this on a real access point. The drivers with a wireless facet are
> [`openwrt`](drivers/openwrt.md) (on the access point, through `remote`) and `sim`. The behaviour was measured with the
> dev controllers (Network 10.6.109 and 11.1.61) and with an OpenWrt virtual machine.

## Models and units

The type of the model decides the kind of a unit: a switch model (`usw`) or an access point model (`uap`). Use
`UAL6` (U6-Lite). `UALR6` (U6-LR) also works.

- unibridge presents the 2.4 GHz and 5 GHz radios that both the model and the device have. It does not support 6 GHz.
- A UniFi radio stands for the first radio of the device in the same band. unibridge does not manage the other radios of
  the device, and says so in the log.
- An access point unit has no `ports` settings. The configuration pages of the web UI hide them for such a model.
- When you change the model of a unit between a switch and an access point, the controller sees a new device. unibridge
  resets the adoption. Remove the old device in the controller, then adopt the new one.
- A switch model on a unit without the switch facet, or an access point model on a unit without the wireless facet, stays
  off with an error. The same is true for an access point model that has no radio in common with the device. The other
  units run.

One target can have a switch unit and an access point unit:

```yaml
targets:
  - name: lab
    driver: sim
    options:
      ports: "8"
      radios: 2g,5g        # unit 1 is the switch, unit 2 is the access point
    units:
      - index: 1
        model: US8
        mac: auto
        serial: auto
      - index: 2
        model: UAL6
        mac: auto
        serial: auto
```

## What the web UI shows

- **Units**: a card of an access point shows each radio (band, channel, up or down), the number of WLANs and the number
  of clients. The "Ports up" number counts switches only.
- **Unit page**: in place of the front panel, the radios with channel, width, TX power, noise and utilization. "auto"
  says that the device chooses the value, a dash says that the value is not known. The tabs are:
  - **WLANs**: name, security, radios, clients, VLAN, hidden, client isolation and traffic. A WLAN that unibridge did not
    make shows as "Not managed by unibridge", without settings. A WLAN with other settings on one radio has its own row.
  - **Clients**: MAC, WLAN, band, signal, rates, traffic and connected time.
  - **Capabilities** and **Raw**.
- **Plans**: the changes by radio, with a mark on each WLAN that becomes open. A held plan has the mark also on
  a change of an open WLAN, and on a radio with an open WLAN that goes on. A password change shows as "Password changed":
  no password is in the web UI or in the admin API.

To try it without a device, run `mise run dev:demo`: the target `lab-ap` of `config/dev.yaml` is a simulated access
point, and the fake controller pushes WLANs to it. A development database from before needs `mise run db:reset` first.

## What works

- WLANs with WPA2, WPA2 and WPA3 together, WPA3 only, and open.
- The VLAN of a WLAN, hidden WLANs, client isolation.
- Radio on or off, channel, channel width, TX power, country. With the TX power `low`, `medium` or `high`, unibridge sets
  the lowest, the middle or the highest power of the radio. A value outside the range of the radio is set to its limit.
- The controller shows the WLANs that unibridge made, their clients and their counters. It does not show WLANs that
  somebody else made on the device.

WPA and WPA2 mixed becomes **WPA2 only**. unibridge never uses WPA version 1 and never uses TKIP.

## What is refused

unibridge does not create a WLAN that it cannot make exactly as UniFi says. The controller shows a commit error for it.
A refused WLAN that already is on the device is removed: it must not run with old settings.

> **A setting that is refused turns a working WLAN off.** For example: you turn on fast roaming (802.11r) in UniFi, and the
> WLAN disappears from the device. After the first push this needs no approval, unless the driver marks the change with
> `mgmt-path`.

| UniFi setting | Result |
| --- | --- |
| WPA Enterprise (802.1X, RADIUS) | the WLAN is not created |
| Guest portal | the WLAN is not created |
| WLAN schedule | the WLAN is not created |
| MAC address filter | the WLAN is not created |
| Private pre-shared keys | the WLAN is not created |
| Fast roaming (802.11r), Hotspot 2.0 | the WLAN is not created |
| Wireless uplink, mesh for one WLAN, dynamic VLAN | the WLAN is not created |
| A VLAN, WPA3, hidden or isolation that the device cannot do | the WLAN is not created |
| A setting of the WLAN, or of its network bridge, that unibridge does not know and that is not off | the WLAN is not created |
| Proxy ARP, BSS transition off, WMM off, multicast filtering, minimum data rate, optional management frame protection with WPA2, and similar options | the WLAN works without the option |
| Band steering, minimum RSSI, load balancing | not applied |
| Bandwidth limits, traffic rules and QoS | not applied, **and the controller shows no commit error** |
| A channel, width or TX power that the radio cannot do | the value is not changed, or the next smaller width is used |

The driver can also refuse a setting. Then unibridge leaves out only that WLAN, radio or country, and applies the rest.

When the push says that Wi-Fi is off, unibridge removes all WLANs that it made.

## When a change fails

A WLAN must not run with old settings, because it can be open or in a wrong VLAN. When the device does not take a change
of a WLAN:

1. unibridge tries the change one more time. The commit error goes away only when the driver confirms the new settings.
2. When this fails too, it removes the WLAN. The controller shows a commit error. To get the WLAN back, change a setting
   in UniFi, so that the controller sends a new push.
3. When it cannot remove the WLAN, for example because the device does not answer, it tries again after 30 seconds, then
   with longer delays up to 5 minutes.

There are three exceptions:

- When the driver marks the removal of a WLAN with `mgmt-path`, unibridge does not remove it. The WLAN keeps its **old
  settings**, and an event names it. unibridge tries the change again and again, because it was approved. The other WLANs
  do not wait for it.
- When the next try needs a change with `mgmt-path` that nobody approved, unibridge makes a new plan of the push after 30
  seconds, and this plan waits for an approval. This happens, for example, when the driver refuses the WLAN now. Until
  then **all WLANs with failed changes keep their old settings**, because the plan makes all its changes or none. So look
  at the plan soon.
- When a newer push with other WLANs waits for an approval, unibridge writes nothing of the older push. The WLANs stay as
  they are until you approve the plan, so do not wait long when a plan makes an open WLAN secure.

A radio or country change that fails is not tried again. The commit error stays until the next push.

## Other limits

- **Blocking a client in UniFi has no effect.**
- unibridge ignores the site setting for wireless meshing and a management VLAN that UniFi sets for the access point.
- Access point models with more than one Ethernet port are not tested.
- When the device does not report one of its radios for some time, unibridge plans no push until the radio is back. After a
  radio is removed for good, restart unibridge. Restart it also when an event says that the device did not report a radio
  when unibridge started: the unit does not present that radio, so unibridge plans no push.
- When the device does not report its radios at the start, the whole target tries again with longer delays, as for a switch.
  When it answers but reports no radios, the unit stays off until you change the target or restart unibridge.
- The controller allows only 4 WLANs on each radio as long as the site settings for wireless meshing are on.

## Safety gate

The first push that changes something after adoption is held. Often this is the push with the first WLAN. Read the plan,
then approve it. unibridge also holds:

- a change that the driver marks with `mgmt-path`: it can cut the way that the device uses for management;
- a change of the **country**, because it changes the allowed channels and TX power. `gate.auto_approve` cannot skip
  this rule.

## Secrets

The push of the controller has the Wi-Fi keys. unibridge does not write them to its database, and masks them in the log,
the events, the plans, the admin API and the recordings.

The mask knows the keys of the pushes since the start of unibridge. After a restart it does not know them until the
controller sends the push again. So a driver must not put a key into an error or a log line, see [adding a driver](adding-a-driver.md).

The database of a wireless unit does not keep the push. So after each restart, the unit reports the config version `?`
(no config), and the controller sends the push again. Network 10.6.109 can take over an unknown version instead, when it
comes soon after a push (measured). So the unit changes between `?` and `0` at each inform until the push comes:

- unibridge compares it with the device again. When something changed on the device, or a WLAN was removed after a failed
  change, unibridge applies the difference, with the safety gate.
- When the controller does not send it in 2 minutes, an event says so. Then change a setting of a WLAN in UniFi.
- A held plan can be approved only after that. Until then, the approval answers that the plan is stale.
