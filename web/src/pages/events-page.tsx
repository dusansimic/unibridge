// SPDX-License-Identifier: BSD-2-Clause
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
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
import { events } from "@/demo/fixtures";

export function EventsPage() {
  return (
    <>
      <PageHeader title="Events" description="Live stream of unit and plan events." />
      <Card className="overflow-x-auto p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>When</TableHead>
              <TableHead>Unit</TableHead>
              <TableHead>Kind</TableHead>
              <TableHead>Message</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {events.map((e) => (
              <TableRow key={e.id}>
                <TableCell className="whitespace-nowrap text-muted-foreground">
                  <RelativeTime date={e.at} />
                </TableCell>
                <TableCell className="font-mono text-xs">{e.unitId}</TableCell>
                <TableCell>
                  <Badge variant="secondary" className="font-mono text-[11px]">
                    {e.kind}
                  </Badge>
                </TableCell>
                <TableCell className="min-w-64">{e.message}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>
    </>
  );
}
