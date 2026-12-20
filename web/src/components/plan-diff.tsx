// SPDX-License-Identifier: BSD-2-Clause
import { ArrowRight, ShieldAlert } from "lucide-react";
import { Fragment } from "react";
import { Badge } from "@/components/ui/badge";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import type { ChangeKind, ChangeView, GateRule } from "@/lib/types";
import { cn } from "@/lib/utils";

const KIND_LABEL: Record<ChangeKind, string> = {
  VLAN_CREATE: "VLAN create",
  VLAN_DELETE: "VLAN delete",
  PORT_PVID: "PVID",
  PORT_MEMBERSHIP: "Membership",
  PORT_ENABLE: "Enable",
  PORT_SPEED: "Speed",
  MIRROR: "Mirror",
  LAG: "LAG",
  SYSTEM_MGMT_VLAN: "Mgmt VLAN",
  SYSTEM_OTHER: "System",
  PORT_NAME: "Name",
};

export const GATE_REASON_TEXT: Record<GateRule, string> = {
  "first-push": "First config push after adoption",
  "wide-change": "Touches many ports",
  "mgmt-path": "Touches the management path",
  "vlan-removal": "Removes a VLAN that is in use",
};

const WARN_TAGS = new Set(["protected-port", "vlan-in-use"]);

export function groupByPort(changes: ChangeView[]): [number, ChangeView[]][] {
  const groups = new Map<number, ChangeView[]>();
  for (const c of changes) {
    const list = groups.get(c.port) ?? [];
    list.push(c);
    groups.set(c.port, list);
  }
  // Port groups by index first, global (port 0) changes last.
  return [...groups.entries()].sort(([a], [b]) => (a === 0 ? 1 : b === 0 ? -1 : a - b));
}

export function GateReasonChips({ reasons }: { reasons: GateRule[] }) {
  if (reasons.length === 0) return null;
  return (
    <ul className="flex flex-wrap gap-2" aria-label="Gate reasons">
      {reasons.map((r) => (
        <li key={r}>
          <Badge
            variant="outline"
            title={GATE_REASON_TEXT[r]}
            className="gap-1 border-warning/40 bg-warning/12 text-warning"
          >
            <ShieldAlert className="size-3" aria-hidden />
            {r}
          </Badge>
        </li>
      ))}
    </ul>
  );
}

export interface PlanDiffProps {
  changes: ChangeView[];
  gateReasons?: GateRule[];
  className?: string;
}

export function PlanDiff({ changes, gateReasons = [], className }: PlanDiffProps) {
  const groups = groupByPort(changes);
  return (
    <div className={cn("space-y-3", className)}>
      <GateReasonChips reasons={gateReasons} />
      {changes.length === 0 ? (
        <p className="text-sm text-muted-foreground">No changes.</p>
      ) : (
        <div className="overflow-x-auto rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Kind</TableHead>
                <TableHead>Field</TableHead>
                <TableHead>Change</TableHead>
                <TableHead>Tags</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {groups.map(([port, list]) => (
                <Fragment key={port}>
                  <TableRow className="bg-muted/50 hover:bg-muted/50" data-testid="plan-diff-group">
                    <TableCell
                      colSpan={4}
                      className="py-1 text-xs font-semibold text-muted-foreground"
                    >
                      {port === 0 ? "Global" : `Port ${port}`}
                    </TableCell>
                  </TableRow>
                  {list.map((c, i) => (
                    <TableRow key={`${port}-${i}`} data-testid="plan-diff-row">
                      <TableCell className="whitespace-nowrap">{KIND_LABEL[c.kind]}</TableCell>
                      <TableCell className="font-mono text-xs">
                        {c.field}
                        {c.vlan > 0 && (
                          <span className="text-muted-foreground"> · VLAN {c.vlan}</span>
                        )}
                      </TableCell>
                      <TableCell>
                        <span className="inline-flex items-center gap-1.5 font-mono text-xs">
                          <span className="rounded bg-danger/10 px-1.5 py-0.5 text-danger line-through decoration-1">
                            {c.oldValue}
                          </span>
                          <ArrowRight className="size-3 text-muted-foreground" aria-hidden />
                          <span className="rounded bg-success/10 px-1.5 py-0.5 text-success">
                            {c.newValue}
                          </span>
                        </span>
                      </TableCell>
                      <TableCell>
                        <span className="flex flex-wrap gap-1">
                          {c.tags.map((t) => (
                            <Badge
                              key={t}
                              variant="outline"
                              className={cn(
                                "text-[11px]",
                                WARN_TAGS.has(t) && "border-danger/40 bg-danger/10 text-danger",
                              )}
                            >
                              {t}
                            </Badge>
                          ))}
                        </span>
                      </TableCell>
                    </TableRow>
                  ))}
                </Fragment>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </div>
  );
}
