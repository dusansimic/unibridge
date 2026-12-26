// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";
import { Check, Info, ShieldAlert } from "lucide-react";
import { useState } from "react";
import { Link, useParams } from "react-router";
import { usePlan, useUnit } from "@/api/hooks";
import { ApprovePlanDialog } from "@/components/approve-plan-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { gateReasonText, PlanDiff } from "@/components/plan-diff";
import { RelativeTime } from "@/components/relative-time";
import { SeedCard } from "@/components/seed/seed-card";
import { StatusBadge } from "@/components/status-badge";
import { TableSkeleton } from "@/components/table-skeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { unitPath } from "@/components/unit-card";

export function PlanDetailPage() {
  const { id = "" } = useParams();
  const planId = Number(id);
  const validId = Number.isInteger(planId) && planId > 0;
  const q = usePlan(validId ? planId : 0);
  const plan = q.data;
  // For the names of radios and WLANs, the marks of open networks and the card of the seed.
  const unit = useUnit(plan?.unitId ?? "").data;
  const wireless = unit?.wireless;
  const [confirming, setConfirming] = useState(false);
  useDocumentTitle(validId ? `Plan #${planId}` : "Plan");

  const notFound =
    !validId ||
    (q.isError && ConnectError.from(q.error).code === Code.NotFound) ||
    (q.isSuccess && !plan);
  if (notFound) {
    return (
      <EmptyState
        title="Plan not found"
        description={`No plan with id "${id}".`}
        action={
          <Button asChild variant="outline" size="sm">
            <Link to="/plans">Back to plans</Link>
          </Button>
        }
      />
    );
  }
  if (q.isPending) return <TableSkeleton rows={6} />;
  if (q.isError || !plan) {
    return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />;
  }
  const failedResults = (plan.results ?? []).filter((r) => !r.ok).length;

  return (
    <>
      <PageHeader
        title={`Plan #${plan.id}`}
        description={
          <>
            <Link
              to={unitPath(plan.unitId)}
              className="font-mono text-xs text-link hover:underline"
            >
              {plan.unitId}
            </Link>{" "}
            · created <RelativeTime date={plan.createdAt} />
            {plan.decidedBy && (
              <>
                {" · "}decided by {plan.decidedBy}
                {plan.decidedAt && (
                  <>
                    {" "}
                    <RelativeTime date={plan.decidedAt} />
                  </>
                )}
              </>
            )}
          </>
        }
        actions={
          <>
            <StatusBadge status={plan.status} />
            {plan.status === "held" && (
              <Button size="sm" onClick={() => setConfirming(true)}>
                <Check /> Approve
              </Button>
            )}
          </>
        }
      />
      {/* An open dialog stays: the reload after an approval must not remove it before its message. */}
      {(plan.status === "held" || confirming) && (
        <ApprovePlanDialog
          plan={plan}
          wireless={wireless}
          open={confirming}
          onOpenChange={setConfirming}
        />
      )}
      <div className="space-y-4">
        {plan.gateReasons.length > 0 && (
          <Alert className="border-warning/40" data-testid="gate-reasons">
            <ShieldAlert />
            <AlertTitle>
              {plan.status === "held" ? "Held for your approval" : "Why this plan was held"}
            </AlertTitle>
            <AlertDescription>
              <ul className="mt-1 list-disc space-y-0.5 pl-4">
                {plan.gateReasons.map((r) => (
                  <li key={r}>
                    <span className="font-mono text-xs">{r}</span>
                    {gateReasonText(r) && <>: {gateReasonText(r)}</>}
                  </li>
                ))}
              </ul>
            </AlertDescription>
          </Alert>
        )}
        {plan.status === "held" && unit && <SeedCard unit={unit} />}
        {plan.status === "held" && (
          <Alert className="border-primary/40 bg-primary/5" data-testid="approve-callout">
            <Info />
            <AlertTitle>What happens if you approve</AlertTitle>
            <AlertDescription>
              <ul className="mt-1 list-disc space-y-0.5 pl-4">
                <li>
                  Unibridge writes {plan.changes.length}{" "}
                  {plan.changes.length === 1 ? "change" : "changes"} to the real device right away.
                </li>
                <li>
                  The plan then shows as applied, or as failed with the error for each change.
                </li>
                <li>
                  A newer config from the controller can supersede this plan before you decide.
                </li>
              </ul>
            </AlertDescription>
          </Alert>
        )}
        {(plan.commitErrors?.length ?? 0) > 0 && (
          <Alert variant="destructive" data-testid="commit-errors">
            <AlertTitle>Rejected config keys</AlertTitle>
            <AlertDescription>
              <ul className="mt-1 space-y-0.5">
                {plan.commitErrors?.map((e, i) => (
                  <li key={`${e.key}-${i}`}>
                    <span className="font-mono text-xs">{e.key}</span>: {e.message}
                  </li>
                ))}
              </ul>
            </AlertDescription>
          </Alert>
        )}
        {failedResults > 0 && (
          <Alert variant="destructive">
            <AlertTitle>
              {failedResults} of {plan.changes.length} changes failed to apply
            </AlertTitle>
          </Alert>
        )}
        <Card className="gap-3 py-4">
          <CardHeader className="px-4">
            <CardTitle className="text-sm">Changes ({plan.changes.length})</CardTitle>
          </CardHeader>
          <CardContent className="px-4">
            <PlanDiff
              changes={plan.changes}
              results={plan.results}
              wireless={wireless}
              held={plan.status === "held"}
            />
          </CardContent>
        </Card>
        <p className="text-xs text-muted-foreground">
          cfgversion <span className="font-mono">{plan.cfgversion}</span>
        </p>
      </div>
    </>
  );
}
