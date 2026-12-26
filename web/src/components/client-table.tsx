// SPDX-License-Identifier: BSD-2-Clause
import { EmptyState } from "@/components/empty-state";
import { Ssid } from "@/components/ssid";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { bandName, DASH, fmtBytes, fmtDuration, fmtRate, signalQuality } from "@/lib/format";
import type { ClientView } from "@/lib/types";

/** counters: the device counts the traffic. Without it a 0 is not a measurement. */
export function ClientTable({ clients, counters }: { clients: ClientView[]; counters: boolean }) {
  const traffic = (c: ClientView, n: number) =>
    counters || c.rxBytes + c.txBytes > 0 ? fmtBytes(n) : DASH;
  if (clients.length === 0) {
    return <EmptyState title="No clients" description="No device is connected to this unit." />;
  }
  return (
    <Card className="overflow-hidden p-0">
      <Table data-testid="client-table">
        <TableHeader>
          <TableRow>
            <TableHead>MAC</TableHead>
            <TableHead>WLAN</TableHead>
            <TableHead>Band</TableHead>
            <TableHead>Signal</TableHead>
            <TableHead className="text-right">RX rate</TableHead>
            <TableHead className="text-right">TX rate</TableHead>
            <TableHead className="text-right">RX</TableHead>
            <TableHead className="text-right">TX</TableHead>
            <TableHead className="text-right">Connected</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {clients.map((c) => (
            <TableRow key={`${c.radio}-${c.wlanId}-${c.mac}`} data-testid="client-row">
              <TableCell className="font-mono text-xs">{c.mac}</TableCell>
              <TableCell className="whitespace-normal">
                <div className="w-max max-w-48 min-w-20">
                  {c.ssid === null ? DASH : <Ssid value={c.ssid} />}
                </div>
              </TableCell>
              <TableCell>{bandName(c.band, c.radio)}</TableCell>
              <TableCell className="tabular-nums">
                {c.signalDbm === 0 ? (
                  DASH
                ) : (
                  <>
                    {c.signalDbm} dBm
                    <span className="ml-1.5 text-xs text-muted-foreground">
                      {signalQuality(c.signalDbm)}
                    </span>
                  </>
                )}
              </TableCell>
              <TableCell className="text-right tabular-nums">{fmtRate(c.rxRateKbps)}</TableCell>
              <TableCell className="text-right tabular-nums">{fmtRate(c.txRateKbps)}</TableCell>
              <TableCell className="text-right tabular-nums">{traffic(c, c.rxBytes)}</TableCell>
              <TableCell className="text-right tabular-nums">{traffic(c, c.txBytes)}</TableCell>
              <TableCell className="text-right tabular-nums">
                {fmtDuration(c.connectedSeconds)}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </Card>
  );
}
