// SPDX-License-Identifier: BSD-2-Clause
import { ArrowUpToLine, Lock } from "lucide-react";
import type { PortView } from "@/lib/types";
import { cn } from "@/lib/utils";

export type PortState = "up-1g" | "up-slow" | "down" | "disabled";

export function portState(p: Pick<PortView, "enabled" | "linkUp" | "speedMbps">): PortState {
  if (!p.enabled) return "disabled";
  if (!p.linkUp) return "down";
  return p.speedMbps >= 1000 ? "up-1g" : "up-slow";
}

const STATE_CLASS: Record<PortState, string> = {
  "up-1g": "bg-port-up border-port-up text-white dark:text-black",
  "up-slow": "bg-warning border-warning text-warning-foreground",
  down: "bg-port-down/60 border-port-down text-muted-foreground",
  disabled: "port-disabled-stripes border-dashed border-port-disabled text-muted-foreground/70",
};

function speedText(p: PortView): string {
  if (!p.enabled) return "disabled";
  if (!p.linkUp) return "link down";
  return p.speedMbps >= 1000 ? `${p.speedMbps / 1000} Gbps` : `${p.speedMbps} Mbps`;
}

export function portDescription(p: PortView): string {
  const flags = [p.isUplink && "uplink", p.isProtected && "protected"].filter(Boolean).join(", ");
  return `Port ${p.index}${p.label ? ` (${p.label})` : ""}: ${speedText(p)}, PVID ${p.pvid}${flags ? `, ${flags}` : ""}`;
}

export interface PortStripProps {
  ports: PortView[];
  onSelect?: (port: PortView) => void;
  selected?: number;
  className?: string;
  size?: "sm" | "md";
}

/** A row of switch ports, like the front panel of a switch. */
export function PortStrip({ ports, onSelect, selected, className, size = "md" }: PortStripProps) {
  return (
    <div
      data-testid="port-strip"
      role="group"
      aria-label="Switch ports"
      className={cn(
        "inline-flex flex-wrap items-end gap-1.5 rounded-lg border bg-muted/60 p-2",
        className,
      )}
    >
      {ports.map((p) => {
        const state = portState(p);
        const box = cn(
          "relative flex flex-col items-center justify-center rounded-[5px] border-2 text-[11px] font-semibold tabular-nums",
          size === "md" ? "size-9" : "size-7",
          STATE_CLASS[state],
          selected === p.index && "ring-2 ring-ring ring-offset-1 ring-offset-background",
        );
        const inner = (
          <>
            <span>{p.index}</span>
            {p.isUplink && (
              <ArrowUpToLine
                aria-hidden
                className="absolute -top-1.5 -right-1.5 size-3.5 rounded-full bg-card p-px text-primary"
              />
            )}
            {p.isProtected && (
              <Lock
                aria-hidden
                className="absolute -right-1.5 -bottom-1.5 size-3.5 rounded-full bg-card p-px text-foreground"
              />
            )}
          </>
        );
        const common = {
          "data-testid": `port-${p.index}`,
          "data-state": state,
          title: portDescription(p),
          "aria-label": portDescription(p),
        };
        return onSelect ? (
          <button
            key={p.index}
            type="button"
            {...common}
            aria-pressed={selected === p.index}
            onClick={() => onSelect(p)}
            className={cn(
              box,
              "cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-ring",
            )}
          >
            {inner}
          </button>
        ) : (
          <div key={p.index} role="img" {...common} className={box}>
            {inner}
          </div>
        );
      })}
    </div>
  );
}

export function PortLegend({ className }: { className?: string }) {
  const items: { state: PortState; label: string }[] = [
    { state: "up-1g", label: "1 Gbps" },
    { state: "up-slow", label: "10/100 Mbps" },
    { state: "down", label: "Link down" },
    { state: "disabled", label: "Disabled" },
  ];
  return (
    <ul className={cn("flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground", className)}>
      {items.map((i) => (
        <li key={i.state} className="flex items-center gap-1.5">
          <span
            className={cn("inline-block size-3 rounded-[3px] border-2", STATE_CLASS[i.state])}
          />
          {i.label}
        </li>
      ))}
      <li className="flex items-center gap-1.5">
        <ArrowUpToLine className="size-3.5 text-primary" aria-hidden /> Uplink
      </li>
      <li className="flex items-center gap-1.5">
        <Lock className="size-3.5" aria-hidden /> Protected
      </li>
    </ul>
  );
}
