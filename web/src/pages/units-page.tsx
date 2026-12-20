// SPDX-License-Identifier: BSD-2-Clause
import { Network } from "lucide-react";
import { useUnits } from "@/api/hooks";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { CardGridSkeleton } from "@/components/table-skeleton";
import { UnitCard } from "@/components/unit-card";
import { useDocumentTitle } from "@/hooks/use-document-title";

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
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3" data-testid="unit-grid">
          {q.data.map((u) => (
            <UnitCard key={u.id} unit={u} />
          ))}
        </div>
      )}
    </>
  );
}
