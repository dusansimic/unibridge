// SPDX-License-Identifier: BSD-2-Clause
// Copies the port config of a switch into UniFi before the first push. The admin sees each write
// before it is sent.
import { Code, ConnectError } from "@connectrpc/connect";
import { ArrowLeft, ArrowRight } from "lucide-react";
import { useState } from "react";
import { Link, useParams } from "react-router";
import { useApplySeed, useController, useSeeds, useUnit } from "@/api/hooks";
import { AdminsOnly } from "@/components/config/admins-only";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { SeedHistory } from "@/components/seed/seed-history";
import { SeedOutcome, type Outcome } from "@/components/seed/seed-outcome";
import { SeedPlanner } from "@/components/seed/seed-planner";
import { PageSkeleton } from "@/components/table-skeleton";
import { unitPath } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { CONTROLLER_PATH } from "@/lib/config-paths";
import { mapSeed } from "@/lib/map";
import { applyFailure } from "@/lib/seed";
import type { UnitView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";

function Seed({ unit }: { unit: UnitView }) {
  const controller = useController();
  const seeds = useSeeds(unit.id);
  const apply = useApplySeed();
  // At the time of the write: the plan that was held then has the config from before the copy.
  const [before, setBefore] = useState({ heldPlanId: 0, firstPushHeld: true });

  const outcome: Outcome | null = apply.data?.seed
    ? { seed: mapSeed(apply.data.seed) }
    : apply.error
      ? { failure: applyFailure(apply.error) }
      : apply.isSuccess
        ? { failure: { kind: "unsure", message: "The answer of unibridge has no result." } }
        : null;

  let body: React.ReactNode;
  if (outcome) {
    body = (
      <SeedOutcome
        outcome={outcome}
        firstPushHeld={before.firstPushHeld}
        firstPushDone={unit.firstPushDone}
        heldPlanId={unit.heldPlanId === before.heldPlanId ? 0 : unit.heldPlanId}
        onNewPlan={apply.reset}
      />
    );
  } else if (unit.firstPushDone && !apply.isPending) {
    body = (
      <EmptyState
        title="The first push is done"
        description="The copy is only possible before the first push of a switch."
      />
    );
  } else if (!unit.adopted && !apply.isPending) {
    body = (
      <EmptyState
        title="The switch is not adopted"
        description="Adopt the switch in UniFi first. Then come back here."
      />
    );
  } else if (controller.data === null) {
    body = (
      <EmptyState
        title="No connection to the UniFi controller"
        description="The copy needs the Controller API: unibridge reads the UniFi config of the switch and writes to it. This is optional."
        action={
          <Button asChild size="sm">
            <Link to={CONTROLLER_PATH}>Set up the Controller API</Link>
          </Button>
        }
      />
    );
  } else if (controller.isPending) {
    body = <PageSkeleton />;
  } else {
    body = (
      <SeedPlanner
        unitId={unit.id}
        running={seeds.data?.some((s) => s.status === "running") ?? false}
        pending={apply.isPending}
        onApply={(request, plan) => {
          setBefore({ heldPlanId: unit.heldPlanId, firstPushHeld: plan.firstPushHeld });
          apply.mutate(request);
        }}
      />
    );
  }

  return (
    <div className="mx-auto w-full max-w-5xl">
      <PageHeader
        title="Copy the switch config to UniFi"
        description={
          <span className="flex flex-wrap items-center gap-x-1.5">
            <span>
              Switch{" "}
              <Link to={unitPath(unit.id)} className="text-link hover:underline">
                {unit.name}
              </Link>
            </span>
            <ArrowRight className="size-3.5" aria-hidden />
            <span className="sr-only">to</span>
            <span>
              UniFi{controller.data ? ` (site ${controller.data.site || "default"})` : ""}
            </span>
          </span>
        }
        actions={
          <Button asChild variant="ghost" size="sm">
            <Link to={unitPath(unit.id)}>
              <ArrowLeft /> Unit
            </Link>
          </Button>
        }
      />
      <div className="space-y-4">
        {body}
        <SeedHistory
          seeds={seeds.data}
          error={seeds.error}
          loading={seeds.isFetching}
          onRetry={() => void seeds.refetch()}
        />
      </div>
    </div>
  );
}

function Loaded({ id }: { id: string }) {
  const q = useUnit(id);
  const unit = q.data;
  const notFound = q.isError && ConnectError.from(q.error).code === Code.NotFound;

  if (unit?.kind === "wireless") {
    return (
      <EmptyState
        title="Not possible for an access point"
        description="unibridge copies only the port config of a switch to UniFi. Make the WLANs in UniFi."
        action={
          <Button asChild variant="outline" size="sm">
            <Link to={unitPath(unit.id)}>Back to the unit</Link>
          </Button>
        }
      />
    );
  }
  // A failed poll keeps the page, also the result of a write.
  if (unit) return <Seed unit={unit} />;
  if (q.isPending) return <PageSkeleton />;
  if (notFound || q.isSuccess) {
    return (
      <EmptyState
        title="Unit not found"
        description={`No unit with id "${id}".`}
        action={
          <Button asChild variant="outline" size="sm">
            <Link to="/units">Back to units</Link>
          </Button>
        }
      />
    );
  }
  return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />;
}

export function SeedPage() {
  const { id = "" } = useParams();
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);
  useDocumentTitle("Copy to UniFi");

  if (!admin) return <AdminsOnly />;
  // Another unit starts with a new page: no plan, selection or result moves over.
  return <Loaded key={id} id={id} />;
}
