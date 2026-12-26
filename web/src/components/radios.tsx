// SPDX-License-Identifier: BSD-2-Clause
import { bandName, DASH } from "@/lib/format";
import type { RadioView } from "@/lib/types";
import { cn } from "@/lib/utils";

export function UpState({ up }: { up: boolean | null }) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 text-xs",
        up ? "text-success" : "text-muted-foreground",
      )}
    >
      <span
        aria-hidden
        className={cn("size-1.5 rounded-full", up ? "bg-success" : "bg-muted-foreground")}
      />
      {up === null ? "Unknown" : up ? "Up" : "Down"}
    </span>
  );
}

/** The value of the state, and "auto" when the config leaves it to the device. */
export function autoValue(value: number, auto: boolean, unit = ""): string {
  if (value === 0) return auto ? "auto" : DASH;
  return `${value}${unit}${auto ? " (auto)" : ""}`;
}

function measure(value: number, unit: string): string {
  return value === 0 ? DASH : `${value} ${unit}`;
}

/** One line for each radio, for the unit card. */
export function RadioSummary({ radios }: { radios: RadioView[] }) {
  return (
    <ul className="space-y-1" aria-label="Radios">
      {radios.map((r) => (
        <li
          key={r.index}
          className="flex items-center justify-between gap-2 rounded-md border px-2.5 py-1 text-xs"
        >
          <span className="font-medium">{bandName(r.band, r.index)}</span>
          <span className="ml-auto text-muted-foreground tabular-nums">
            Channel {r.channel !== 0 ? r.channel : r.channelAuto ? "auto" : DASH}
          </span>
          <UpState up={r.up} />
        </li>
      ))}
    </ul>
  );
}

function Fact({ name, value }: { name: string; value: string }) {
  return (
    <>
      <dt className="text-muted-foreground">{name}</dt>
      <dd className="text-right tabular-nums">{value}</dd>
    </>
  );
}

export function RadioCards({ radios }: { radios: RadioView[] }) {
  if (radios.length === 0) {
    return <p className="text-sm text-muted-foreground">No radio data yet.</p>;
  }
  return (
    <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3" data-testid="radios">
      {radios.map((r) => (
        <li key={r.index} className="rounded-lg border p-3" data-testid={`radio-${r.index}`}>
          <div className="mb-2 flex items-center justify-between gap-2">
            <p className="min-w-0 font-medium">
              {bandName(r.band, r.index)}
              {r.name && (
                <span className="ml-1.5 font-mono text-xs font-normal break-all text-muted-foreground">
                  {r.name}
                </span>
              )}
            </p>
            <UpState up={r.up} />
          </div>
          <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-xs">
            <Fact name="Channel" value={autoValue(r.channel, r.channelAuto)} />
            <Fact name="Width" value={measure(r.widthMhz, "MHz")} />
            <Fact name="TX power" value={autoValue(r.txPowerDbm, r.txPowerAuto, " dBm")} />
            <Fact name="Noise" value={measure(r.noiseDbm, "dBm")} />
            <Fact name="Utilization" value={r.utilization === null ? DASH : `${r.utilization} %`} />
          </dl>
        </li>
      ))}
    </ul>
  );
}
