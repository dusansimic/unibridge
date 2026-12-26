// SPDX-License-Identifier: BSD-2-Clause
import { Activity, Cable, FileClock, Network, TriangleAlert } from "lucide-react";
import { useUnits } from "@/api/hooks";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { StatCard } from "@/components/stat-card";
import { CardGridSkeleton } from "@/components/table-skeleton";
import { UnitCard } from "@/components/unit-card";
import type { UnitView } from "@/lib/types";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { summarizeUnits } from "@/lib/summary";

function UnitsSummary({ units }: { units: UnitView[] }) {
  const s = summarizeUnits(units);
  return (
    <div className="mb-4 grid grid-cols-2 gap-3 lg:grid-cols-4" data-testid="units-summary">
      <StatCard
        label="Units online"
        value={`${s.online} / ${s.total}`}
        hint={s.online === s.total ? "All connected" : `${s.total - s.online} not connected`}
        icon={Activity}
        data-testid="stat-online"
      />
      <StatCard
        label="Held plans"
        value={s.heldPlans}
        hint={s.heldPlans > 0 ? "Waiting for approval" : "Nothing to approve"}
        icon={FileClock}
        tone={s.heldPlans > 0 ? "warning" : undefined}
        data-testid="stat-held"
      />
      <StatCard
        label="Ports up"
        value={s.switches > 0 ? `${s.portsUp} / ${s.portsTotal}` : "\u2014"}
        hint={s.switches > 0 ? "Link up and enabled" : "No switches"}
        icon={Cable}
        data-testid="stat-ports"
      />
      <StatCard
        label="Unhealthy"
        value={s.unhealthy}
        hint={s.unhealthy > 0 ? "Needs attention" : "All units healthy"}
        icon={TriangleAlert}
        tone={s.unhealthy > 0 ? "danger" : undefined}
        data-testid="stat-unhealthy"
      />
    </div>
  );
}

export function UnitsPage() {
  useDocumentTitle("Units");
  const q = useUnits();
  return (
    <>
      <PageHeader title="Units" description="Devices presented to the controller." />
      {q.isPending ? (
        <CardGridSkeleton />
      ) : q.isError ? (
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : q.data.length === 0 ? (
        <EmptyState
          icon={Network}
          title="No units configured"
          description="Add a target and units to the unibridge config file, then restart the daemon."
        />
      ) : (
        <>
          <UnitsSummary units={q.data} />
          <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3" data-testid="unit-grid">
            {q.data.map((u) => (
              <UnitCard key={u.id} unit={u} />
            ))}
          </div>
        </>
      )}
    </>
  );
}
