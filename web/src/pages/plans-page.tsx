// SPDX-License-Identifier: BSD-2-Clause
import { Link } from "react-router";
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { plans } from "@/demo/fixtures";

export function PlansPage() {
  return (
    <>
      <PageHeader
        title="Plans"
        description="Config changes held for approval, and their history."
      />
      <Card className="overflow-x-auto p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Plan</TableHead>
              <TableHead>Unit</TableHead>
              <TableHead>Status</TableHead>
              <TableHead className="text-right">Changes</TableHead>
              <TableHead>Created</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {plans.map((p) => (
              <TableRow key={p.id}>
                <TableCell>
                  <Link to={`/plans/${p.id}`} className="font-medium text-primary hover:underline">
                    #{p.id}
                  </Link>
                </TableCell>
                <TableCell className="font-mono text-xs">{p.unitId}</TableCell>
                <TableCell>
                  <StatusBadge status={p.status} />
                </TableCell>
                <TableCell className="text-right tabular-nums">{p.changes.length}</TableCell>
                <TableCell className="text-muted-foreground">
                  <RelativeTime date={p.createdAt} />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>
    </>
  );
}
