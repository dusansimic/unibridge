// SPDX-License-Identifier: BSD-2-Clause
// The plan of a seed and the button that writes it. The page shows one plan, and the button is only
// active while that plan is the one of the selection on the screen.
import { useEffect, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { AlertCircle, CopyPlus, Info, RefreshCw, TriangleAlert } from "lucide-react";
import { Link } from "react-router";
import { useSeedPlan } from "@/api/hooks";
import { ErrorAlert } from "@/components/error-alert";
import { PlanDiff } from "@/components/plan-diff";
import { ConfirmSeedDialog } from "@/components/seed/confirm-seed-dialog";
import { WriteList } from "@/components/seed/write-list";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { CONTROLLER_PATH } from "@/lib/config-paths";
import { errorMessage } from "@/lib/errors";
import { mapSeedPlan } from "@/lib/map";
import { planMatches, plural, selectVlan, writeCounts } from "@/lib/seed";
import type { SeedPlanView, SeedVlanView } from "@/lib/types";
import { cn } from "@/lib/utils";

/** A plan with the request that made it. */
interface Answer {
  plan: SeedPlanView;
  /** The `createVlans` of the request. ApplySeed gets the same list. */
  createVlans: number[];
  request: number;
}

const OPEN_CHANGES_MAX = 24;

interface Selection {
  vlans: number[];
  /** Changes with each new request, also for the same VLANs. */
  request: number;
}

function Section({
  title,
  children,
  ...props
}: { title: string; children: React.ReactNode } & React.ComponentProps<typeof Card>) {
  return (
    <Card className="gap-3 py-4" {...props}>
      <CardHeader className="px-4">
        <CardTitle className="text-sm">
          <h2>{title}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-3 px-4">{children}</CardContent>
    </Card>
  );
}

function MissingVlans({
  vlans,
  selected,
  onSelect,
}: {
  vlans: SeedVlanView[];
  selected: number[];
  onSelect: (vlan: number, on: boolean) => void;
}) {
  if (vlans.length === 0) {
    return (
      <p className="text-muted-foreground">UniFi has a network for each VLAN of the switch.</p>
    );
  }
  return (
    <>
      <div
        id="seed-vlan-warning"
        className="flex gap-2 rounded-lg border border-warning/50 bg-warning/10 px-3 py-2"
      >
        <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden />
        <p>
          A new network is VLAN-only, without gateway and DHCP.{" "}
          <strong>
            &quot;Allow All&quot; ports of all UniFi devices in the site carry it, too
          </strong>
          , not only ports of this switch.
        </p>
      </div>
      <ul className="divide-y rounded-lg border">
        {vlans.map((v) => {
          const id = `seed-vlan-${v.vlan}`;
          return (
            <li key={v.vlan} className="flex gap-3 px-3 py-2">
              <input
                id={id}
                type="checkbox"
                className="mt-0.5 size-4 shrink-0 accent-primary"
                checked={selected.includes(v.vlan)}
                disabled={v.problem !== ""}
                onChange={(e) => onSelect(v.vlan, e.target.checked)}
                aria-describedby={`${id}-ports seed-vlan-warning`}
              />
              <div className="min-w-0">
                <label htmlFor={id} className="font-medium [overflow-wrap:anywhere]">
                  VLAN {v.vlan}: create network &quot;{v.name}&quot;
                </label>
                <p id={`${id}-ports`} className="text-xs text-muted-foreground">
                  {v.ports.length === 0
                    ? "No port uses it."
                    : `Used by ${v.ports.length === 1 ? "port" : "ports"} ${v.ports.join(", ")}.`}
                  {v.problem && (
                    <span className="block text-danger [overflow-wrap:anywhere]">{v.problem}</span>
                  )}
                </p>
              </div>
            </li>
          );
        })}
      </ul>
    </>
  );
}

function NotCopied({ plan }: { plan: SeedPlanView }) {
  return (
    <>
      {plan.skipped.length === 0 ? (
        <p className="text-muted-foreground">No port with a difference is left out.</p>
      ) : (
        <ul className="divide-y rounded-lg border" data-testid="skipped-ports">
          {plan.skipped.map((s) => (
            <li key={s.port} className="grid gap-x-3 px-3 py-1.5 sm:grid-cols-[11rem_1fr]">
              <span className="font-medium">
                Port {s.port}
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                  UniFi port {s.unifiPort}
                </span>
              </span>
              <ul className="min-w-0 text-warning [overflow-wrap:anywhere]">
                {s.reasons.map((r) => (
                  <li key={r}>{r}</li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      )}
      <ul
        className="list-disc space-y-0.5 pl-5 text-muted-foreground [overflow-wrap:anywhere]"
        data-testid="seed-notes"
      >
        {plan.notes.map((n) => (
          <li key={n}>{n}</li>
        ))}
      </ul>
    </>
  );
}

function PlanError({
  error,
  onRetry,
  onReset,
}: {
  error: unknown;
  onRetry: () => void;
  onReset: () => void;
}) {
  const { code } = ConnectError.from(error);
  if (code !== Code.Aborted && code !== Code.FailedPrecondition) {
    return <ErrorAlert title="Could not make the plan" error={error} onRetry={onRetry} />;
  }
  const stale = code === Code.Aborted;
  return (
    <Alert variant="destructive" data-testid="plan-error">
      <AlertCircle />
      <AlertTitle>{stale ? "The plan is out of date" : "The copy is not possible now"}</AlertTitle>
      <AlertDescription className="space-y-2 [overflow-wrap:anywhere]">
        <p>{errorMessage(error)}</p>
        <div className="flex flex-wrap items-center gap-3">
          <Button size="sm" variant="outline" onClick={stale ? onReset : onRetry}>
            <RefreshCw /> Make a new plan
          </Button>
          {!stale && <Link to={CONTROLLER_PATH}>Check the Controller API</Link>}
        </div>
      </AlertDescription>
    </Alert>
  );
}

export function SeedPlanner({
  unitId,
  running,
  pending,
  onApply,
}: {
  unitId: string;
  /** The history has a seed of this unit that runs. */
  running: boolean;
  /** ApplySeed runs. */
  pending: boolean;
  onApply: (
    request: { unitId: string; createVlans: number[]; digest: string },
    plan: SeedPlanView,
  ) => void;
}) {
  const [selection, setSelection] = useState<Selection>({ vlans: [], request: 0 });
  const [answer, setAnswer] = useState<Answer | null>(null);
  const [confirming, setConfirming] = useState<Answer | null>(null);
  const { mutate, isPending: loading, error } = useSeedPlan();

  useEffect(() => {
    // The callback runs only for the newest request, so an old answer cannot replace a newer one.
    mutate(
      { unitId, createVlans: selection.vlans },
      {
        onSuccess: (r) => {
          if (!r.plan) return;
          setAnswer({
            plan: mapSeedPlan(r.plan),
            createVlans: selection.vlans,
            request: selection.request,
          });
        },
      },
    );
  }, [mutate, unitId, selection]);

  const request = (vlans: number[]) => setSelection((s) => ({ vlans, request: s.request + 1 }));
  const reload = () => request(selection.vlans);

  const current = !loading && !error && answer?.request === selection.request;
  const plan = answer?.plan;
  const failed = !loading && !!error;

  if (!plan) {
    if (failed) return <PlanError error={error} onRetry={reload} onReset={() => request([])} />;
    return (
      <div className="space-y-3" data-testid="loading" aria-busy="true">
        <p role="status" className="text-muted-foreground">
          Reading the switch and UniFi...
        </p>
        <Skeleton className="h-24" />
        <Skeleton className="h-48" />
      </div>
    );
  }

  const matches = planMatches(plan, unitId, answer.createVlans);
  // Why the button is not active.
  const blocked = failed
    ? "There is no current plan."
    : !current
      ? "Updating the plan..."
      : running
        ? "A copy for this switch runs now. Wait for its result below."
        : !matches
          ? "The plan does not match the selection. Make a new plan."
          : plan.writes.length === 0
            ? "There is nothing to write."
            : "";

  return (
    <div className="space-y-4">
      <p className="text-muted-foreground [overflow-wrap:anywhere]">
        Device in UniFi: <span className="font-medium text-foreground">{plan.deviceName}</span>,
        site <span className="font-medium text-foreground">{plan.site}</span> at{" "}
        <span className="font-mono text-xs">{plan.controllerUrl}</span>
      </p>
      {failed && <PlanError error={error} onRetry={reload} onReset={() => request([])} />}
      <Section title="Missing networks" data-testid="missing-vlans">
        <MissingVlans
          vlans={plan.missingVlans}
          selected={selection.vlans}
          onSelect={(vlan, on) => request(selectVlan(selection.vlans, vlan, on))}
        />
      </Section>
      {!failed && (
        <div
          className={cn("space-y-4", !current && "opacity-50")}
          aria-busy={!current}
          data-testid="seed-plan"
        >
          <Section title={`What will be written (${plan.writes.length})`}>
            {plan.writes.length === 0 ? (
              <p className="text-muted-foreground">Nothing is written with this selection.</p>
            ) : (
              <>
                <p className="text-muted-foreground">
                  {writeCounts(plan.writes)}. Port numbers are the ones of the switch.
                </p>
                <WriteList writes={plan.writes} />
              </>
            )}
          </Section>
          <Section title={`Differences: UniFi now → switch (${plan.changes.length})`}>
            <p className="text-muted-foreground">
              How the config of UniFi differs from the switch. A port under &quot;Not copied&quot;
              stays as it is in UniFi.
            </p>
            {/* A long table starts closed: it does not change what is written. */}
            <details open={plan.changes.length <= OPEN_CHANGES_MAX}>
              <summary className="mb-2 cursor-pointer text-link">
                {plural(plan.changes.length, "difference")}
              </summary>
              <PlanDiff changes={plan.changes} />
            </details>
          </Section>
          <Section title={`Not copied (${plural(plan.skipped.length, "port")})`}>
            <NotCopied plan={plan} />
          </Section>
        </div>
      )}
      <Card className="gap-3 border-primary/40 py-4" data-testid="seed-apply">
        <CardContent className="flex flex-col items-start gap-3 px-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="space-y-1">
            <p className="flex items-center gap-2 font-medium">
              <Info className="size-4 shrink-0 text-link" aria-hidden />
              {current
                ? `${writeCounts(plan.writes)} will be written. ${plural(plan.skipped.length, "port")} not copied.`
                : "No current plan."}
            </p>
            <p id="seed-blocked" role="status" className="text-xs text-muted-foreground">
              {blocked ||
                (plan.firstPushHeld
                  ? "The first push stays held until you approve it."
                  : "The safety gate does not hold the first push: the switch gets it without your approval.")}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" onClick={reload} disabled={loading}>
              <RefreshCw className={loading ? "animate-spin" : undefined} /> New plan
            </Button>
            <Button
              onClick={() => setConfirming(answer)}
              disabled={blocked !== "" || pending}
              aria-describedby="seed-blocked"
            >
              <CopyPlus /> Write to UniFi...
            </Button>
          </div>
        </CardContent>
      </Card>
      {confirming && (
        <ConfirmSeedDialog
          plan={confirming.plan}
          pending={pending}
          onClose={() => setConfirming(null)}
          onConfirm={() =>
            onApply(
              { unitId, createVlans: confirming.createVlans, digest: confirming.plan.digest },
              confirming.plan,
            )
          }
        />
      )}
    </div>
  );
}
