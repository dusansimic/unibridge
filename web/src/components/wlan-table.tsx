// SPDX-License-Identifier: BSD-2-Clause
import { LockOpen } from "lucide-react";
import { EmptyState } from "@/components/empty-state";
import { UpState } from "@/components/radios";
import { Ssid } from "@/components/ssid";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { bandName, DASH, fmtBytes, fmtCount } from "@/lib/format";
import type { WlanSecurityView, WlanView } from "@/lib/types";
import { cn } from "@/lib/utils";

const SECURITY_LABEL: Record<WlanSecurityView, string> = {
  open: "Open",
  wpa2: "WPA2",
  "wpa2-wpa3": "WPA2/WPA3",
  wpa3: "WPA3",
  unknown: "Unknown",
};

export function SecurityBadge({ security }: { security: WlanSecurityView }) {
  const open = security === "open";
  return (
    <Badge
      variant="outline"
      data-security={security}
      className={cn(
        "gap-1 text-[11px]",
        open && "border-warning/40 bg-warning/12 text-warning",
        security === "unknown" && "text-muted-foreground",
      )}
    >
      {open && <LockOpen className="size-3" aria-hidden />}
      {SECURITY_LABEL[security]}
    </Badge>
  );
}

function WlanRow({ wlan, counters }: { wlan: WlanView; counters: boolean }) {
  const managed = wlan.id !== "";
  const clients = wlan.radios.reduce((n, r) => n + r.clients, 0);
  const rx = wlan.radios.reduce((n, r) => n + r.rxBytes, 0);
  const tx = wlan.radios.reduce((n, r) => n + r.txBytes, 0);
  // Without a state or without counters, 0 is not a measurement.
  const measured = managed && wlan.radios.some((r) => r.up !== null);
  const traffic = (n: number) => ((counters && measured) || rx + tx > 0 ? fmtBytes(n) : DASH);
  const options = [wlan.hidden && "Hidden", wlan.clientIsolation && "Client isolation"].filter(
    (o) => o !== false,
  );
  return (
    <TableRow data-testid="wlan-row">
      <TableCell className="whitespace-normal">
        <div className="w-max max-w-56 min-w-24 font-medium">
          <Ssid value={wlan.ssid} />
        </div>
        {!managed && (
          <Badge variant="outline" className="mt-1 text-[11px] text-muted-foreground">
            Not managed by unibridge
          </Badge>
        )}
      </TableCell>
      <TableCell>{managed ? <SecurityBadge security={wlan.security} /> : DASH}</TableCell>
      <TableCell>
        <ul className="space-y-1">
          {wlan.radios.map((r) => (
            <li key={r.radio} className="flex items-center gap-2" data-testid="wlan-radio">
              <Badge variant="secondary" className="text-[11px]">
                {bandName(r.band, r.radio)}
              </Badge>
              <UpState up={r.up} />
            </li>
          ))}
        </ul>
      </TableCell>
      <TableCell className="text-right tabular-nums">
        {measured || clients > 0 ? fmtCount(clients) : DASH}
      </TableCell>
      <TableCell className="tabular-nums">
        {wlan.vlan === 0 ? "Untagged" : (wlan.vlan ?? DASH)}
      </TableCell>
      <TableCell>
        {options.length === 0 ? (
          DASH
        ) : (
          <span className="flex flex-col items-start gap-1">
            {options.map((o) => (
              <Badge key={o} variant="outline" className="text-[11px]">
                {o}
              </Badge>
            ))}
          </span>
        )}
      </TableCell>
      <TableCell className="text-right tabular-nums">{traffic(rx)}</TableCell>
      <TableCell className="text-right tabular-nums">{traffic(tx)}</TableCell>
    </TableRow>
  );
}

export function WlanTable({ wlans, counters }: { wlans: WlanView[]; counters: boolean }) {
  if (wlans.length === 0) {
    return <EmptyState title="No WLANs" description="The device has not reported WLANs." />;
  }
  return (
    <div className="space-y-2">
      <Card className="overflow-hidden p-0">
        <Table data-testid="wlan-table">
          <TableHeader>
            <TableRow>
              <TableHead>Name (SSID)</TableHead>
              <TableHead>Security</TableHead>
              <TableHead>Radios</TableHead>
              <TableHead className="text-right">Clients</TableHead>
              <TableHead>VLAN</TableHead>
              <TableHead>Options</TableHead>
              <TableHead className="text-right">RX</TableHead>
              <TableHead className="text-right">TX</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {wlans.map((w) => (
              <WlanRow key={w.key} wlan={w} counters={counters} />
            ))}
          </TableBody>
        </Table>
      </Card>
      <p className="text-xs text-muted-foreground">Passwords are never shown here.</p>
    </div>
  );
}
