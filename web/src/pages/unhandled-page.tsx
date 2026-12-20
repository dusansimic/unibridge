// SPDX-License-Identifier: BSD-2-Clause
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { unhandledKeys } from "@/demo/fixtures";

export function UnhandledPage() {
  return (
    <>
      <PageHeader
        title="Unhandled keys"
        description="Config keys the controller sent that no module handles. Names only, never values."
      />
      <Card className="overflow-x-auto p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Key</TableHead>
              <TableHead>Unit</TableHead>
              <TableHead className="text-right">Count</TableHead>
              <TableHead>First seen</TableHead>
              <TableHead>Last seen</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {unhandledKeys.map((k) => (
              <TableRow key={`${k.unitId}:${k.key}`}>
                <TableCell className="font-mono text-xs">{k.key}</TableCell>
                <TableCell className="font-mono text-xs">{k.unitId}</TableCell>
                <TableCell className="text-right tabular-nums">{k.count}</TableCell>
                <TableCell className="text-muted-foreground">
                  <RelativeTime date={k.firstSeen} />
                </TableCell>
                <TableCell className="text-muted-foreground">
                  <RelativeTime date={k.lastSeen} />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>
    </>
  );
}
