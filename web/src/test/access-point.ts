// SPDX-License-Identifier: BSD-2-Clause
// An access point message for tests: invented names and documentation or local MACs.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { UnitKind, UnitSchema } from "@/gen/unibridge/admin/v1/admin_pb";
import {
  WifiBand,
  WlanSecurity,
  type WirelessSnapshotSchema,
} from "@/gen/unibridge/model/v1/model_pb";

type Snapshot = MessageInitShape<typeof WirelessSnapshotSchema>;

export const snapshot: Snapshot = {
  radios: [
    {
      index: 1,
      up: true,
      channel: 6,
      widthMhz: 20,
      txPowerDbm: 20,
      noiseDbm: -95,
      utilizationPercent: 0,
    },
    { index: 2, up: false },
  ],
  config: {
    country: "DE",
    radios: [
      { radio: 1, channel: 0, txPowerDbm: 0 },
      { radio: 2, channel: 36 },
    ],
    wlans: [
      { radio: 2, id: "home", ssid: "Home", security: WlanSecurity.WPA2_PSK },
      { radio: 1, id: "home", ssid: "Home", security: WlanSecurity.WPA2_PSK },
      { radio: 1, id: "split", ssid: "Split", security: WlanSecurity.OPEN },
      { radio: 2, id: "split", ssid: "Split", security: WlanSecurity.WPA3_SAE, vlan: 20 },
      { radio: 1, id: "odd", ssid: "Odd", hidden: true, clientIsolation: true },
    ],
  },
  wlans: [
    { radio: 1, ssid: "by-hand", up: true },
    { radio: 1, id: "home", ssid: "Home", up: true, rxBytes: 2048n, txBytes: 4096n },
    { radio: 2, id: "home", ssid: "Home", up: false },
  ],
  clients: [
    { mac: "02:00:00:00:00:03", radio: 1, wlanId: "split", signalDbm: -80 },
    {
      mac: "02:00:00:00:00:02",
      radio: 2,
      wlanId: "home",
      signalDbm: -50,
      rxRateKbps: 433_300,
      connectedSeconds: 3700n,
    },
    { mac: "02:00:00:00:00:01", radio: 1, wlanId: "home" },
  ],
};

export function accessPointMsg(wireless: Snapshot | undefined = snapshot) {
  return create(UnitSchema, {
    id: "lab-ap/1",
    name: "lab-ap",
    target: "lab-ap",
    driver: "sim",
    model: "UAL6",
    kind: UnitKind.ACCESS_POINT,
    mac: "02:00:00:00:00:10",
    wirelessInfo: {
      radios: [
        { index: 1, name: "radio0", band: WifiBand.WIFI_BAND_2G4 },
        { index: 2, name: "radio1", band: WifiBand.WIFI_BAND_5G },
      ],
      caps: { wpa3: true, clientCounters: true, vlan: true, vlanIds: [0, 20] },
    },
    wireless,
  });
}
