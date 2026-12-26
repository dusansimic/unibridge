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
import type { ChangeKind, ChangeResultView, ChangeView, GateRule } from "@/lib/types";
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

export const GATE_REASON_TEXT: Record<string, string> = {
  "first-push": "First config from the controller after adoption",
  "wide-change": "Changes more ports than the auto-apply limit",
  "mgmt-path": "Touches the management VLAN path",
  "vlan-removal": "Removes a VLAN that a port still uses",
  "vlan-mode": "Switches the device to 802.1Q VLAN mode \u2014 this resets its VLAN table",
  country: "Changes the Wi-Fi country \u2014 this changes the allowed channels and TX power",
};

/** Plain-language text for a gate reason, or undefined when the reason is not known. */
export function gateReasonText(reason: GateRule): string | undefined {
  return Object.hasOwn(GATE_REASON_TEXT, reason) ? GATE_REASON_TEXT[reason] : undefined;
}

/** A gate reason chip. Known reasons are amber; unknown ones are neutral and show the raw id. */
export function GateReasonBadge({ reason, className }: { reason: GateRule; className?: string }) {
  const text = gateReasonText(reason);
  return (
    <Badge
      variant="outline"
      title={text ?? reason}
      data-known={text ? "true" : "false"}
      className={cn(
        "gap-1 text-[11px]",
        text
          ? "border-warning/40 bg-warning/12 text-warning"
          : "border-border bg-muted text-muted-foreground",
        className,
      )}
    >
      {text && <ShieldAlert className="size-3" aria-hidden />}
      {reason}
    </Badge>
  );
}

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
          <GateReasonBadge reason={r} />
        </li>
      ))}
    </ul>
  );
}

function ResultCell({ result }: { result?: ChangeResultView }) {
  if (!result) return <span className="text-muted-foreground">-</span>;
  if (result.ok) return <span className="font-medium text-success">OK</span>;
  return <span className="font-medium text-danger">{result.error || "Failed"}</span>;
}

export interface PlanDiffProps {
  changes: ChangeView[];
  gateReasons?: GateRule[];
  /** Apply results; when given, a Result column is shown. */
  results?: ChangeResultView[];
  className?: string;
}

export function PlanDiff({ changes, gateReasons = [], results, className }: PlanDiffProps) {
  const groups = groupByPort(changes);
  const showResults = !!results && results.length > 0;
  const cols = showResults ? 5 : 4;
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
                {showResults && <TableHead>Result</TableHead>}
              </TableRow>
            </TableHeader>
            <TableBody>
              {groups.map(([port, list]) => (
                <Fragment key={port}>
                  <TableRow className="bg-muted/50 hover:bg-muted/50" data-testid="plan-diff-group">
                    <TableCell
                      colSpan={cols}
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
                      {showResults && (
                        <TableCell className="text-xs" data-testid="plan-diff-result">
                          <ResultCell result={results?.find((r) => r.changeIndex === c.index)} />
                        </TableCell>
                      )}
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
