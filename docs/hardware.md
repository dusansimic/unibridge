# Hardware and environment

Test hardware of the project owner. unibridge is not affiliated with Ubiquiti, TP-Link or MikroTik.

The `mikrotik` driver is **not tested on real hardware**, only on RouterOS CHR in a virtual machine
(see [drivers/mikrotik.md](drivers/mikrotik.md)). The hardware below is for the other parts.

| Item | Value |
| --- | --- |
| Switch | TP-Link TL-SG108E |
| Hardware revision | V6.0 |
| Switch firmware | 1.0.0 Build 20250710 Rel.71093 |
| Gateway / controller | UniFi Cloud Gateway Ultra (UCG Ultra) |
| UniFi Network version | 11.1.61 |

## Notes

- The `tplink-ess` driver uses `github.com/davidlukac/escp-go`. That library is verified on
  SG108E V6 with firmware 20230218 and 20250710. It does not support firmware older than 2023.
- The switch counts packets only. It has no byte counters, so the driver reports 0 bytes.
- The switch answers ESCP requests with broadcast to UDP 29809. Run one real-hardware instance per host
  unless address reuse is proven to work (see the plan, phase P3).
- Recovery from a bad configuration: factory reset of the switch.
- Since Network 11, Ubiquiti ships the Network application only inside UniFi OS Server.
  The dev controller therefore runs the UniFi OS Server container, never on the host.
