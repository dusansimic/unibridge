// SPDX-License-Identifier: BSD-2-Clause
import { CircleCheck, CircleHelp, CircleX, LoaderCircle } from "lucide-react";
import { ErrorAlert } from "@/components/error-alert";
import { RelativeTime } from "@/components/relative-time";
import { WriteList } from "@/components/seed/write-list";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { plural, statusSummary } from "@/lib/seed";
import type { SeedStatus, SeedView } from "@/lib/types";
import { cn } from "@/lib/utils";

const STATUS = {
  running: { label: "Running", icon: LoaderCircle, class: "border-primary/30 text-link" },
  applied: { label: "Applied", icon: CircleCheck, class: "border-success/40 text-success" },
  failed: { label: "Failed", icon: CircleX, class: "border-danger/40 text-danger" },
  interrupted: { label: "Interrupted", icon: CircleHelp, class: "border-warning/40 text-warning" },
  unknown: { label: "Unknown", icon: CircleHelp, class: "border-warning/40 text-warning" },
} satisfies Record<SeedStatus, object>;

function Entry({ seed }: { seed: SeedView }) {
  const { label, icon: Icon, class: cls } = STATUS[seed.status];
  return (
    <li className="space-y-1.5 px-3 py-2" data-testid="seed-entry">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <Badge variant="outline" data-status={seed.status} className={cn("gap-1", cls)}>
          <Icon className="size-3" aria-hidden />
          {label}
        </Badge>
        <span className="text-muted-foreground">
          by {seed.createdBy}, <RelativeTime date={seed.createdAt} />
        </span>
        <span className="text-xs">{statusSummary(seed.writes)}</span>
      </div>
      {seed.error && <p className="text-danger [overflow-wrap:anywhere]">{seed.error}</p>}
      {seed.writes.length > 0 && (
        <details>
          <summary className="cursor-pointer text-link">
            Show {plural(seed.writes.length, "write")}
          </summary>
          <div className="pt-2">
            <WriteList writes={seed.writes} result />
          </div>
        </details>
      )}
    </li>
  );
}

export function SeedHistory({
  seeds,
  error,
  loading,
  onRetry,
}: {
  seeds: SeedView[] | undefined;
  /** The last load failed: the list can be out of date. */
  error: unknown;
  loading: boolean;
  onRetry: () => void;
}) {
  return (
    <Card className="gap-3 py-4" data-testid="seed-history">
      <CardHeader className="px-4">
        <CardTitle className="text-sm">
          <h2>Earlier copies of this switch</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-3 px-4">
        {!!error && (
          <ErrorAlert
            title="Could not load the history"
            error={error}
            onRetry={onRetry}
            retrying={loading}
          />
        )}
        {!seeds ? (
          !error && <Skeleton className="h-10" />
        ) : seeds.length === 0 ? (
          <p className="text-muted-foreground">None yet.</p>
        ) : (
          <ul className="divide-y rounded-lg border">
            {seeds.map((s) => (
              <Entry key={s.id} seed={s} />
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
