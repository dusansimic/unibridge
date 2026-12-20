// SPDX-License-Identifier: BSD-2-Clause
import { Workflow } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { usePlans } from "@/api/hooks";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { GATE_REASON_TEXT } from "@/components/plan-diff";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { TableSkeleton } from "@/components/table-skeleton";
import { unitPath } from "@/components/unit-card";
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
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useDocumentTitle } from "@/hooks/use-document-title";
import type { PlanStatus, PlanView } from "@/lib/types";

const FILTERS = ["held", "all", "applied", "failed", "superseded"] as const;
type Filter = (typeof FILTERS)[number];

const LABEL: Record<Filter, string> = {
  held: "Held",
  all: "All",
  applied: "Applied",
  failed: "Failed",
  superseded: "Superseded",
};

export function matchesFilter(status: PlanStatus, f: Filter): boolean {
  if (f === "all") return true;
  if (f === "applied") return status === "applied" || status === "auto-applied";
  return status === f;
}

export function PlansPage() {
  useDocumentTitle("Plans");
  const q = usePlans();
  const [filter, setFilter] = useState<Filter>("held");
  const plans: PlanView[] = q.data ?? [];
  const shown = plans.filter((p) => matchesFilter(p.status, filter));
  const heldCount = plans.filter((p) => p.status === "held").length;

  return (
    <>
      <PageHeader
        title="Plans"
        description="Config changes held for approval, and their history."
      />
      <Tabs value={filter} onValueChange={(v) => setFilter(v as Filter)} className="mb-3">
        <TabsList className="max-w-full overflow-x-auto">
          {FILTERS.map((f) => (
            <TabsTrigger key={f} value={f}>
              {LABEL[f]}
              {f === "held" && heldCount > 0 && (
                <Badge className="ml-1 h-4 min-w-4 px-1 text-[10px]">{heldCount}</Badge>
              )}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      {q.isPending ? (
        <TableSkeleton />
      ) : q.isError ? (
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : shown.length === 0 ? (
        <EmptyState
          icon={Workflow}
          title={filter === "held" ? "Nothing is waiting for approval" : "No plans here"}
          description={
            filter === "held"
              ? "Held plans show up here when a config push needs your review."
              : "No plans match this filter."
          }
        />
      ) : (
        <Card className="overflow-x-auto p-0">
          <Table data-testid="plans-table">
            <TableHeader>
              <TableRow>
                <TableHead>Plan</TableHead>
                <TableHead>Unit</TableHead>
                <TableHead>Status</TableHead>
                <TableHead className="text-right">Changes</TableHead>
                <TableHead>Gate reasons</TableHead>
                <TableHead>Created</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((p) => (
                <TableRow key={p.id}>
                  <TableCell>
                    <Link
                      to={`/plans/${p.id}`}
                      className="font-medium text-primary hover:underline"
                    >
                      #{p.id}
                    </Link>
                  </TableCell>
                  <TableCell>
                    <Link to={unitPath(p.unitId)} className="font-mono text-xs hover:underline">
                      {p.unitId}
                    </Link>
                  </TableCell>
                  <TableCell>
                    <StatusBadge status={p.status} />
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{p.changes.length}</TableCell>
                  <TableCell>
                    <span className="flex flex-wrap gap-1">
                      {p.gateReasons.length === 0 ? (
                        <span className="text-muted-foreground">-</span>
                      ) : (
                        p.gateReasons.map((r) => (
                          <Badge
                            key={r}
                            variant="outline"
                            title={GATE_REASON_TEXT[r]}
                            className="border-warning/40 bg-warning/10 text-[11px] text-warning"
                          >
                            {r}
                          </Badge>
                        ))
                      )}
                    </span>
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    <RelativeTime date={p.createdAt} />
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
