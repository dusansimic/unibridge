// SPDX-License-Identifier: BSD-2-Clause
import { Link } from "react-router";
import { PortStrip } from "@/components/port-strip";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { UnitView } from "@/lib/types";

export function unitPath(id: string): string {
  return `/units/${encodeURIComponent(id)}`;
}

export function UnitCard({ unit }: { unit: UnitView }) {
  return (
    <Card className="gap-3 py-4 transition-shadow hover:shadow-md">
      <CardHeader className="gap-1 px-4">
        <div className="flex items-start justify-between gap-2">
          <CardTitle className="min-w-0 truncate text-base">
            <Link to={unitPath(unit.id)} className="hover:underline">
              {unit.name}
            </Link>
          </CardTitle>
          <StatusBadge status={unit.health} />
        </div>
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
          <Badge variant="secondary" className="font-mono">
            {unit.model}
          </Badge>
          <span>{unit.target}</span>
          <span aria-hidden>·</span>
          <span>{unit.driver}</span>
        </div>
      </CardHeader>
      <CardContent className="space-y-3 px-4">
        <PortStrip ports={unit.ports} size="sm" />
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
          <StatusBadge status={unit.informState} />
          <span>
            Last inform <RelativeTime date={unit.lastInform} />
          </span>
        </div>
        {unit.heldPlanId > 0 && (
          <Link
            to={`/plans/${unit.heldPlanId}`}
            className="block rounded-md border border-warning/40 bg-warning/10 px-2.5 py-1.5 text-xs font-medium text-warning hover:bg-warning/15"
          >
            Plan {unit.heldPlanId} is waiting for approval
          </Link>
        )}
      </CardContent>
    </Card>
  );
}
