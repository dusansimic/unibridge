// SPDX-License-Identifier: BSD-2-Clause
import { Check } from "lucide-react";
import { Link, useParams } from "react-router";
import { toast } from "sonner";
import { EmptyState } from "@/components/empty-state";
import { PageHeader } from "@/components/page-header";
import { PlanDiff } from "@/components/plan-diff";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { findPlan } from "@/demo/fixtures";

export function PlanDetailPage() {
  const { id = "" } = useParams();
  const plan = findPlan(Number(id));
  if (!plan) {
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
  return (
    <>
      <PageHeader
        title={`Plan #${plan.id}`}
        description={
          <>
            {plan.unitId} · created <RelativeTime date={plan.createdAt} />
          </>
        }
        actions={
          <>
            <StatusBadge status={plan.status} />
            {plan.status === "held" && (
              <Button size="sm" onClick={() => toast.info("Demo data: approve is not wired yet.")}>
                <Check /> Approve
              </Button>
            )}
          </>
        }
      />
      <Card className="gap-3 py-4">
        <CardHeader className="px-4">
          <CardTitle className="text-sm">Changes ({plan.changes.length})</CardTitle>
        </CardHeader>
        <CardContent className="px-4">
          <PlanDiff changes={plan.changes} gateReasons={plan.gateReasons} />
        </CardContent>
      </Card>
    </>
  );
}
