// SPDX-License-Identifier: BSD-2-Clause
import { Link } from "react-router";
import { PortStrip } from "@/components/port-strip";
import { RadioSummary } from "@/components/radios";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { UnitView, WirelessView } from "@/lib/types";

export function unitPath(id: string): string {
  return `/units/${encodeURIComponent(id)}`;
}

function count(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

/** What an access point card shows in place of the port strip. */
function WirelessSummary({ wifi }: { wifi: WirelessView }) {
  const own = new Set(wifi.wlans.filter((w) => w.id !== "").map((w) => w.id)).size;
  const foreign = wifi.wlans.filter((w) => w.id === "").length;
  return (
    <div className="space-y-1.5" data-testid="wireless-summary">
      {wifi.radios.length === 0 ? (
        <p className="text-xs text-muted-foreground">No radio data yet.</p>
      ) : (
        <RadioSummary radios={wifi.radios} />
      )}
      <p className="text-xs text-muted-foreground">
        {wifi.known ? (
          <>
            {count(own, "WLAN")}
            {foreign > 0 && ` \u00b7 ${foreign} not managed`}
            {` \u00b7 ${count(wifi.clients.length, "client")}`}
          </>
        ) : (
          "WLANs and clients not known yet"
        )}
      </p>
    </div>
  );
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
        {unit.wireless ? (
          <WirelessSummary wifi={unit.wireless} />
        ) : (
          <PortStrip ports={unit.ports} size="sm" />
        )}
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
