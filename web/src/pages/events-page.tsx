// SPDX-License-Identifier: BSD-2-Clause
import { format } from "date-fns";
import { CalendarClock, Pause, Play } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useEventHistory, useUnits } from "@/api/hooks";
import { useLiveEvents, type LiveStatus } from "@/api/live-events";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { NativeSelect } from "@/components/native-select";
import { PageHeader } from "@/components/page-header";
import { TONE_CLASS } from "@/components/status-badge";
import { TableSkeleton } from "@/components/table-skeleton";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { eventTone, filterEvents, KNOWN_KINDS, mergeEvents } from "@/lib/events";
import { cn } from "@/lib/utils";

const STATUS_TEXT: Record<LiveStatus, string> = {
  connecting: "Connecting...",
  live: "Live",
  reconnecting: "Reconnecting...",
  paused: "Paused",
};

export function EventsPage() {
  useDocumentTitle("Events");
  const [paused, setPaused] = useState(false);
  const [unitId, setUnitId] = useState("");
  const [kind, setKind] = useState("");
  const history = useEventHistory();
  const units = useUnits();
  const { refetch } = history;
  const { events: live, status } = useLiveEvents(paused, () => void refetch());

  // After a pause, fetch what happened meanwhile.
  const wasPaused = useRef(false);
  useEffect(() => {
    if (wasPaused.current && !paused) void refetch();
    wasPaused.current = paused;
  }, [paused, refetch]);

  const merged = useMemo(() => mergeEvents(history.data ?? [], live), [history.data, live]);
  const shown = useMemo(() => filterEvents(merged, unitId, kind), [merged, unitId, kind]);
  const unitOptions = useMemo(() => {
    const ids = new Set<string>((units.data ?? []).map((u) => u.id));
    merged.forEach((e) => e.unitId && ids.add(e.unitId));
    return [...ids].sort();
  }, [units.data, merged]);
  const kindOptions = useMemo(() => {
    const ks = new Set<string>(KNOWN_KINDS);
    merged.forEach((e) => ks.add(e.kind));
    return [...ks].sort();
  }, [merged]);

  return (
    <>
      <PageHeader
        title="Events"
        description="Live stream of unit and plan events."
        actions={
          <>
            <Badge
              variant="outline"
              data-testid="live-status"
              data-status={status}
              className={cn(
                "gap-1.5",
                status === "live" && "border-success/40 bg-success/10 text-success",
              )}
            >
              <span
                aria-hidden
                className={cn(
                  "size-1.5 rounded-full",
                  status === "live" ? "bg-success" : "bg-muted-foreground",
                )}
              />
              {STATUS_TEXT[status]}
            </Badge>
            <Button
              size="sm"
              variant="outline"
              aria-pressed={paused}
              onClick={() => setPaused((p) => !p)}
            >
              {paused ? <Play /> : <Pause />} {paused ? "Resume" : "Pause"}
            </Button>
          </>
        }
      />
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <label className="flex items-center gap-2 text-sm text-muted-foreground">
          Unit
          <NativeSelect value={unitId} onChange={(e) => setUnitId(e.target.value)}>
            <option value="">All units</option>
            {unitOptions.map((u) => (
              <option key={u} value={u}>
                {u}
              </option>
            ))}
          </NativeSelect>
        </label>
        <label className="flex items-center gap-2 text-sm text-muted-foreground">
          Kind
          <NativeSelect value={kind} onChange={(e) => setKind(e.target.value)}>
            <option value="">All kinds</option>
            {kindOptions.map((k) => (
              <option key={k} value={k}>
                {k}
              </option>
            ))}
          </NativeSelect>
        </label>
      </div>
      {history.isPending ? (
        <TableSkeleton rows={8} />
      ) : history.isError && live.length === 0 ? (
        <ErrorAlert
          error={history.error}
          onRetry={() => void history.refetch()}
          retrying={history.isFetching}
        />
      ) : shown.length === 0 ? (
        <EmptyState
          icon={CalendarClock}
          title="No events"
          description={
            unitId || kind ? "No events match these filters." : "Events appear here as they happen."
          }
        />
      ) : (
        <Card className="overflow-x-auto p-0">
          <Table data-testid="events-table">
            <TableHeader>
              <TableRow>
                <TableHead>When</TableHead>
                <TableHead>Unit</TableHead>
                <TableHead>Kind</TableHead>
                <TableHead>Message</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((e) => (
                <TableRow key={e.id} data-testid="event-row">
                  <TableCell className="whitespace-nowrap text-muted-foreground tabular-nums">
                    <time dateTime={e.at.toISOString()}>{format(e.at, "MMM d, HH:mm:ss")}</time>
                  </TableCell>
                  <TableCell className="font-mono text-xs">{e.unitId || "-"}</TableCell>
                  <TableCell>
                    <Badge
                      variant="outline"
                      data-tone={eventTone(e.kind)}
                      className={cn(
                        "gap-1.5 font-mono text-[11px]",
                        TONE_CLASS[eventTone(e.kind)].badge,
                      )}
                    >
                      <span
                        aria-hidden
                        className={cn("size-1.5 rounded-full", TONE_CLASS[eventTone(e.kind)].dot)}
                      />
                      {e.kind}
                    </Badge>
                  </TableCell>
                  <TableCell className="min-w-64 whitespace-normal">{e.message}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Card>
      )}
    </>
  );
}
