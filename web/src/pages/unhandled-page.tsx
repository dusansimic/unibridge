// SPDX-License-Identifier: BSD-2-Clause
import { HelpCircle } from "lucide-react";
import { Link } from "react-router";
import { useUnhandledKeys } from "@/api/hooks";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { TableSkeleton } from "@/components/table-skeleton";
import { unitPath } from "@/components/unit-card";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useDocumentTitle } from "@/hooks/use-document-title";

export function UnhandledPage() {
  useDocumentTitle("Unhandled keys");
  const q = useUnhandledKeys();
  return (
    <>
      <PageHeader
        title="Unhandled keys"
        description="Config keys the controller sent that no module handles. Names only, never values."
      />
      {q.isPending ? (
        <TableSkeleton />
      ) : q.isError ? (
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : q.data.length === 0 ? (
        <EmptyState
          icon={HelpCircle}
          title="No unhandled keys"
          description="Every config key from the controller was understood."
        />
      ) : (
        <Card className="overflow-x-auto p-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Unit</TableHead>
                <TableHead>Key pattern</TableHead>
                <TableHead className="text-right">Count</TableHead>
                <TableHead>First seen</TableHead>
                <TableHead>Last seen</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {q.data.map((k) => (
                <TableRow key={`${k.unitId}:${k.key}`}>
                  <TableCell>
                    <Link to={unitPath(k.unitId)} className="font-mono text-xs hover:underline">
                      {k.unitId}
                    </Link>
                  </TableCell>
                  <TableCell className="font-mono text-xs">{k.key}</TableCell>
                  <TableCell className="text-right tabular-nums">{k.count}</TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    <RelativeTime date={k.firstSeen} />
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    <RelativeTime date={k.lastSeen} />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Card>
      )}
    </>
  );
}
