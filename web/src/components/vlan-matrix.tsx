// SPDX-License-Identifier: BSD-2-Clause
import type { PortMembership, VlanView } from "@/lib/types";
import { cn } from "@/lib/utils";

export type Membership = "U" | "T" | "-";

export function membershipOf(p: PortMembership, vlan: number): Membership {
  if (p.untagged.includes(vlan)) return "U";
  if (p.tagged.includes(vlan)) return "T";
  return "-";
}

export interface VlanMatrixProps {
  ports: PortMembership[];
  vlans: VlanView[];
  className?: string;
}

const CELL_CLASS: Record<Membership, string> = {
  U: "bg-primary/15 text-accent-foreground font-semibold",
  T: "bg-warning/15 text-warning font-semibold",
  "-": "text-muted-foreground/60",
};

const LABEL: Record<Membership, string> = {
  U: "untagged",
  T: "tagged",
  "-": "excluded",
};

/** Ports (rows) by VLANs (columns). U untagged, T tagged, - excluded, star = PVID. */
export function VlanMatrix({ ports, vlans, className }: VlanMatrixProps) {
  return (
    <div className={cn("space-y-2", className)}>
      <div className="overflow-x-auto rounded-lg border">
        <table className="w-full text-center text-xs" data-testid="vlan-matrix">
          <thead>
            <tr className="bg-muted/50">
              <th scope="col" className="px-3 py-1.5 text-left font-medium text-muted-foreground">
                Port
              </th>
              {vlans.map((v) => (
                <th key={v.id} scope="col" className="px-3 py-1.5 font-medium" title={v.name}>
                  <div className="tabular-nums">{v.id}</div>
                  <div className="max-w-20 truncate text-[10px] font-normal text-muted-foreground">
                    {v.name}
                  </div>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {ports.map((p) => (
              <tr key={p.index} className="border-t">
                <th scope="row" className="px-3 py-1.5 text-left font-medium tabular-nums">
                  {p.index}
                </th>
                {vlans.map((v) => {
                  const m = membershipOf(p, v.id);
                  const pvid = p.pvid === v.id;
                  return (
                    <td
                      key={v.id}
                      data-testid={`cell-${p.index}-${v.id}`}
                      data-membership={m}
                      data-pvid={pvid}
                      aria-label={`Port ${p.index}, VLAN ${v.id}: ${LABEL[m]}${pvid ? ", PVID" : ""}`}
                      className={cn("px-3 py-1.5 tabular-nums", CELL_CLASS[m])}
                    >
                      {m}
                      {pvid && <span aria-hidden>{"\u2605"}</span>}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="text-xs text-muted-foreground">
        U untagged, T tagged, - excluded, {"\u2605"} PVID.
      </p>
    </div>
  );
}
