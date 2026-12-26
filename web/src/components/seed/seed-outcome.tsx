// SPDX-License-Identifier: BSD-2-Clause
// What happened after "Write to UniFi".
import { CircleCheck, CircleHelp, CircleX, RefreshCw } from "lucide-react";
import { useEffect, useRef } from "react";
import { Link } from "react-router";
import { WriteList } from "@/components/seed/write-list";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { statusSummary, type ApplyFailure } from "@/lib/seed";
import type { SeedView } from "@/lib/types";
import { cn } from "@/lib/utils";

const TONE = {
  success: { icon: CircleCheck, border: "border-success/50", text: "text-success" },
  danger: { icon: CircleX, border: "border-danger/60", text: "text-danger" },
  warning: { icon: CircleHelp, border: "border-warning/60", text: "text-warning" },
};

function headline(seed: SeedView): [keyof typeof TONE, string, string] {
  switch (seed.status) {
    case "applied":
      return ["success", "Written to UniFi", "All writes are done."];
    case "failed":
      return [
        "danger",
        "The copy failed",
        "Nothing is rolled back: the writes that are done stay in UniFi.",
      ];
    case "running":
      return ["warning", "The copy still runs", "See the history below for its result."];
    case "interrupted":
      return ["warning", "The copy was interrupted", "Check the config in UniFi."];
    default:
      return ["warning", "The result is not known", "Check the config in UniFi."];
  }
}

const FAILURE: Record<ApplyFailure["kind"], [keyof typeof TONE, string, string]> = {
  stale: [
    "danger",
    "The plan was out of date",
    "Something changed after the plan was made. Nothing was written.",
  ],
  refused: ["danger", "Nothing was written", "unibridge refused the request."],
  unsure: [
    "warning",
    "No answer from unibridge",
    "The writes can be done or not. Look at the history below and at the config in UniFi before " +
      "you try again.",
  ],
};

export type Outcome = { seed: SeedView } | { failure: ApplyFailure };

export function SeedOutcome({
  outcome,
  firstPushHeld,
  firstPushDone,
  heldPlanId,
  onNewPlan,
}: {
  outcome: Outcome;
  firstPushHeld: boolean;
  /** The push came already. A push without changes gives no plan. */
  firstPushDone: boolean;
  /** The held plan that came after the write, 0 while there is none. */
  heldPlanId: number;
  onNewPlan: () => void;
}) {
  const seed = "seed" in outcome ? outcome.seed : null;
  const [tone, title, text] =
    "seed" in outcome ? headline(outcome.seed) : FAILURE[outcome.failure.kind];
  const { icon: Icon, border, text: textClass } = TONE[tone];
  const ref = useRef<HTMLHeadingElement>(null);
  // The button that the user used is gone, so the focus goes to the result.
  useEffect(() => ref.current?.focus(), []);
  const sent = seed?.writes.some((w) => w.status === "done" || w.status === "unknown");

  return (
    <Card className={cn("gap-3 py-4", border)} data-testid="seed-outcome">
      <CardContent className="space-y-3 px-4">
        <div className="space-y-1">
          <h2
            ref={ref}
            tabIndex={-1}
            className={cn(
              "flex scroll-mt-20 items-center gap-2 text-base font-semibold",
              textClass,
            )}
          >
            <Icon className="size-5 shrink-0" aria-hidden />
            {title}
          </h2>
          <p>{text}</p>
          {"failure" in outcome && (
            <p className="text-muted-foreground [overflow-wrap:anywhere]">
              {outcome.failure.message}
            </p>
          )}
          {seed?.error && <p className="text-danger [overflow-wrap:anywhere]">{seed.error}</p>}
        </div>
        {seed && seed.writes.length > 0 && (
          <>
            <p className="font-medium">{statusSummary(seed.writes)}</p>
            <WriteList writes={seed.writes} result />
          </>
        )}
        {sent && (
          <div className="space-y-1 rounded-lg border border-primary/40 bg-primary/5 px-3 py-2">
            <p className="font-medium">
              {firstPushDone
                ? "The first push is done."
                : firstPushHeld
                  ? "UniFi sends a new push now. Review it in the held plan."
                  : "UniFi sends a new push now. The safety gate does not hold it."}
            </p>
            {firstPushDone && (
              <p className="text-muted-foreground">
                If it had no changes, the switch and UniFi match and there is no plan to approve.
              </p>
            )}
            {!firstPushDone && heldPlanId === 0 && firstPushHeld && (
              <p className="text-muted-foreground">
                Waiting for the new plan. This can take some seconds. Do not approve the old plan:
                it has the config from before the copy.
              </p>
            )}
            {!firstPushDone && heldPlanId > 0 && (
              <>
                <Link className="text-link hover:underline" to={`/plans/${heldPlanId}`}>
                  Review held plan #{heldPlanId}
                </Link>
                <p className="text-muted-foreground">
                  UniFi can send a push in the middle of the copy, too. If this plan still changes a
                  copied port, do not approve it: wait for the next plan.
                </p>
              </>
            )}
          </div>
        )}
        <Button variant="outline" size="sm" onClick={onNewPlan}>
          <RefreshCw /> Make a new plan
        </Button>
      </CardContent>
    </Card>
  );
}
