// SPDX-License-Identifier: BSD-2-Clause
// The ports of one unit: the uplink, the protected ports and the optional port map.
import { ArrowUpToLine, Lock } from "lucide-react";
import { useRef, useState } from "react";
import { FieldMessage } from "@/components/config/fields";
import { NativeSelect } from "@/components/native-select";
import { Input } from "@/components/ui/input";
import {
  editorPorts,
  mapPorts,
  portMapProblem,
  setMapOn,
  setUplink,
  toggleProtected,
  type PortsForm,
} from "@/lib/port-rules";
import { cn } from "@/lib/utils";

export interface PortEditorProps {
  value: PortsForm;
  /** Ports of the model; 0 when the model is not known. */
  portCount: number;
  onChange: (value: PortsForm) => void;
  /** For example "unit 1"; it names the controls for screen readers. */
  unitLabel: string;
  id: string;
  errors?: { uplink?: string; protected?: string; map?: string };
}

export function PortEditor({
  value,
  portCount,
  onChange,
  unitLabel,
  id,
  errors = {},
}: PortEditorProps) {
  const ports = editorPorts(value, portCount);
  // The field that gets the focus when the map has an error. A server error names no port.
  const badMapPort = errors.map ? (portMapProblem(value)?.port ?? value.uplink) : undefined;
  // One tab stop for the whole row; the arrow keys move inside it.
  const [focused, setFocused] = useState(value.uplink);
  const current = ports.includes(focused) ? focused : ports[0];
  const row = useRef<HTMLDivElement>(null);

  function move(e: React.KeyboardEvent, port: number) {
    const i = ports.indexOf(port);
    const to =
      e.key === "ArrowRight" || e.key === "ArrowDown"
        ? ports[i + 1]
        : e.key === "ArrowLeft" || e.key === "ArrowUp"
          ? ports[i - 1]
          : e.key === "Home"
            ? ports[0]
            : e.key === "End"
              ? ports[ports.length - 1]
              : null;
    if (to === null) return;
    e.preventDefault();
    if (to === undefined) return;
    setFocused(to);
    row.current?.querySelector<HTMLButtonElement>(`[data-port="${to}"]`)?.focus();
  }

  return (
    <div className="space-y-3">
      <div className="space-y-1">
        <label className="flex flex-wrap items-center gap-2 text-sm font-medium">
          Uplink port
          <NativeSelect
            id={`${id}-uplink`}
            aria-label={`Uplink port of ${unitLabel}`}
            aria-invalid={!!errors.uplink}
            aria-describedby={`${id}-uplink-error`}
            value={String(value.uplink)}
            onChange={(e) => onChange(setUplink(value, Number(e.target.value)))}
          >
            {(portCount === 0 || value.uplink > portCount) && (
              <option value={value.uplink}>{value.uplink}</option>
            )}
            {Array.from({ length: portCount }, (_, i) => (
              <option key={i + 1} value={i + 1}>
                {i + 1}
              </option>
            ))}
          </NativeSelect>
        </label>
        <FieldMessage id={`${id}-uplink-error`} error={errors.uplink} />
      </div>

      <div className="space-y-1.5">
        <p className="text-sm font-medium">Protected ports</p>
        <p id={`${id}-protected-help`} className="text-xs text-muted-foreground">
          unibridge never changes a protected port. Select a port to protect it or to remove the
          protection. The uplink is always protected.
        </p>
        <div
          ref={row}
          role="toolbar"
          aria-label={`Protected ports of ${unitLabel}`}
          aria-describedby={`${id}-protected-help ${id}-protected-error`}
          className="flex flex-wrap items-start gap-x-2 gap-y-1 rounded-lg border bg-muted/60 p-2.5"
        >
          {ports.map((port) => {
            const uplink = port === value.uplink;
            const on = uplink || value.protected.includes(port);
            const beyond = portCount > 0 && port > portCount;
            return (
              <span key={port} className="flex flex-col items-center gap-0.5">
                <button
                  type="button"
                  data-port={port}
                  data-invalid={errors.protected && beyond ? true : undefined}
                  tabIndex={port === current ? 0 : -1}
                  aria-pressed={on}
                  aria-disabled={uplink || undefined}
                  aria-label={
                    uplink
                      ? `Port ${port}, uplink, always protected`
                      : beyond
                        ? `Protect port ${port}, not on this model`
                        : `Protect port ${port}`
                  }
                  title={uplink ? "The uplink is always protected" : undefined}
                  onClick={() => onChange(toggleProtected(value, port))}
                  onFocus={() => setFocused(port)}
                  onKeyDown={(e) => move(e, port)}
                  className={cn(
                    "flex size-9 items-center justify-center rounded-[5px] border-2 text-[11px] font-semibold tabular-nums outline-none focus-visible:ring-3 focus-visible:ring-ring",
                    uplink
                      ? "cursor-default border-primary bg-primary/10"
                      : on
                        ? "cursor-pointer border-foreground bg-secondary"
                        : "cursor-pointer border-port-down bg-background text-muted-foreground hover:border-foreground",
                    beyond && "border-dashed border-destructive text-destructive",
                  )}
                >
                  {port}
                </button>
                <span aria-hidden className="flex h-3.5 gap-0.5">
                  {uplink && <ArrowUpToLine className="size-3 text-link" />}
                  {on && <Lock className="size-3" />}
                </span>
              </span>
            );
          })}
        </div>
        <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
          <li className="flex items-center gap-1.5">
            <ArrowUpToLine className="size-3.5 text-link" aria-hidden /> Uplink
          </li>
          <li className="flex items-center gap-1.5">
            <Lock className="size-3.5" aria-hidden /> Protected
          </li>
        </ul>
        <FieldMessage id={`${id}-protected-error`} error={errors.protected} />
      </div>

      <div className="space-y-2">
        <label className="flex items-center gap-2 text-sm font-medium">
          <input
            type="checkbox"
            className="size-4 accent-primary"
            checked={value.mapOn}
            onChange={(e) => onChange(setMapOn(value, e.target.checked, portCount))}
          />
          Port map
        </label>
        <p className="text-xs text-muted-foreground">
          {value.mapOn
            ? "Enter the device port number for each UniFi port. An empty field means no device port."
            : "Same port numbers: a UniFi port and the device port have the same number."}
        </p>
        {value.mapOn && (
          <fieldset
            aria-label={`Port map of ${unitLabel}`}
            aria-describedby={`${id}-map-error`}
            className="grid grid-cols-2 gap-x-3 gap-y-2 sm:grid-cols-4 lg:grid-cols-6"
          >
            {mapPorts(value, portCount).map((port) => (
              <label key={port} className="flex items-center gap-2 text-xs">
                <span className="w-14 shrink-0 tabular-nums">Port {port}</span>
                <Input
                  inputMode="numeric"
                  autoComplete="off"
                  aria-label={`Device port for port ${port} of ${unitLabel}`}
                  aria-invalid={port === badMapPort}
                  aria-describedby={port === badMapPort ? `${id}-map-error` : undefined}
                  value={value.map[port] ?? ""}
                  onChange={(e) =>
                    onChange({ ...value, map: { ...value.map, [port]: e.target.value } })
                  }
                />
              </label>
            ))}
          </fieldset>
        )}
        <FieldMessage id={`${id}-map-error`} error={errors.map} />
      </div>
    </div>
  );
}
