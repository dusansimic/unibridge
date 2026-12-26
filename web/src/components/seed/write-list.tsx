// SPDX-License-Identifier: BSD-2-Clause
// The writes of a plan or of a seed: each network and each port with its fields.
import { ArrowRight, CircleCheck, CircleHelp, CircleMinus, CircleX } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { fieldValue, writeTitle } from "@/lib/seed";
import type { SeedFieldView, SeedWriteStatus, SeedWriteView } from "@/lib/types";
import { cn } from "@/lib/utils";

const STATUS = {
  done: { label: "Done", icon: CircleCheck, class: "border-success/40 bg-success/10 text-success" },
  failed: { label: "Failed", icon: CircleX, class: "border-danger/40 bg-danger/10 text-danger" },
  unknown: {
    label: "Unknown",
    icon: CircleHelp,
    class: "border-warning/40 bg-warning/12 text-warning",
  },
  skipped: {
    label: "Not sent",
    icon: CircleMinus,
    class: "border-border bg-muted text-muted-foreground",
  },
  planned: {
    label: "No result yet",
    icon: CircleHelp,
    class: "border-border bg-muted text-muted-foreground",
  },
} satisfies Record<SeedWriteStatus, object>;

function WriteStatusBadge({ status }: { status: SeedWriteStatus }) {
  const { label, icon: Icon, class: cls } = STATUS[status];
  return (
    <Badge variant="outline" data-status={status} className={cn("gap-1 font-medium", cls)}>
      <Icon className="size-3" aria-hidden />
      {label}
    </Badge>
  );
}

function Value({ value, tone }: { value: string; tone: "before" | "after" }) {
  return (
    <span
      className={cn(
        "rounded px-1.5 py-0.5 [overflow-wrap:anywhere]",
        value === ""
          ? "bg-muted text-muted-foreground italic"
          : tone === "before"
            ? "bg-danger/10 text-danger line-through decoration-1"
            : "bg-success/10 text-success",
      )}
    >
      {fieldValue(value)}
    </span>
  );
}

function Field({ field, isNew }: { field: SeedFieldView; isNew: boolean }) {
  // A new network has no value before.
  const change = !isNew || field.before !== "";
  return (
    // On a narrow screen the values follow the name on the same line, so long plans stay short.
    <div className="flex flex-wrap items-center gap-x-3 px-3 py-1 sm:grid sm:grid-cols-[minmax(0,13rem)_minmax(0,1fr)]">
      <dt className="py-0.5 font-mono text-muted-foreground [overflow-wrap:anywhere]">
        {field.name}
      </dt>
      <dd className="flex min-w-0 flex-wrap items-center gap-1.5 font-mono">
        {change && (
          <>
            <span className="sr-only">from</span>
            <Value value={field.before} tone="before" />
            <ArrowRight className="size-3 shrink-0 text-muted-foreground" aria-hidden />
            <span className="sr-only">to</span>
          </>
        )}
        <Value value={field.after} tone="after" />
      </dd>
    </div>
  );
}

/** `result`: the writes were sent, so each one shows its status. */
export function WriteList({ writes, result }: { writes: SeedWriteView[]; result?: boolean }) {
  return (
    <ul className="grid items-start gap-2 xl:grid-cols-2" data-testid="write-list">
      {writes.map((w) => {
        const isNew = w.port === 0;
        return (
          <li
            key={isNew ? `vlan-${w.vlan}` : `port-${w.port}`}
            className={cn(
              "min-w-0 rounded-lg border text-xs",
              result && w.status === "failed" && "border-danger/60",
              result && w.status === "unknown" && "border-warning/60",
            )}
            data-testid="seed-write"
          >
            <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/50 px-3 py-1.5">
              <h3 className="font-semibold">
                {writeTitle(w)}
                {!isNew && (
                  <span className="ml-1.5 font-normal text-muted-foreground">
                    UniFi port {w.unifiPort}
                  </span>
                )}
              </h3>
              {result && <WriteStatusBadge status={w.status} />}
            </div>
            <dl className="divide-y">
              {w.fields.map((f) => (
                <Field key={f.name} field={f} isNew={isNew} />
              ))}
            </dl>
            {w.error && (
              <p className="border-t px-3 py-1.5 text-danger [overflow-wrap:anywhere]">{w.error}</p>
            )}
            {result && w.status === "unknown" && (
              <p className="border-t px-3 py-1.5 text-warning">
                It can be written or not. Check it in UniFi.
              </p>
            )}
          </li>
        );
      })}
    </ul>
  );
}
