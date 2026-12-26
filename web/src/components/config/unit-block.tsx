// SPDX-License-Identifier: BSD-2-Clause
// One unit of a target: index, model, identity, ports and safety gate.
import { Trash2 } from "lucide-react";
import { Field, FieldMessage } from "@/components/config/fields";
import { ModelSelect } from "@/components/config/model-select";
import { PortEditor } from "@/components/config/port-editor";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import type { UnitForm } from "@/lib/config-form";
import type { ModelOptionView } from "@/lib/types";

const RULE_TEXT: Record<string, string> = {
  "first-push": "The first config after adoption, or after an edit of the ports or the device.",
  "wide-change": "A plan that changes more ports than the maximum.",
  "mgmt-path": "A plan that can cut the management path of the device.",
  "vlan-removal": "A plan that removes a VLAN that a port uses.",
};

/** MAC address or serial: made by unibridge, or typed by the user. */
function AutoField({
  id,
  label,
  unitLabel,
  auto,
  value,
  placeholder,
  error,
  onChange,
  onBlur,
}: {
  id: string;
  label: string;
  unitLabel: string;
  auto: boolean;
  value: string;
  placeholder: string;
  error?: string;
  onChange: (auto: boolean, value: string) => void;
  onBlur: () => void;
}) {
  return (
    <div className="space-y-1.5">
      {auto ? (
        <>
          <p className="text-sm font-medium">{label}</p>
        </>
      ) : (
        <Field
          id={id}
          label={label}
          className="font-mono"
          placeholder={placeholder}
          value={value}
          error={error}
          onChange={(v) => onChange(false, v)}
          onBlur={onBlur}
        />
      )}
      <label className="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          className="size-4 accent-primary"
          aria-label={`Automatic ${label} of ${unitLabel}`}
          checked={auto}
          onChange={(e) => onChange(e.target.checked, value)}
        />
        Automatic
      </label>
    </div>
  );
}

export function UnitBlock({
  unit,
  number,
  models,
  gateRules,
  errors,
  onChange,
  onRemove,
  onBlur,
}: {
  unit: UnitForm;
  /** Position in the list, from 0. It names the fields as the server does. */
  number: number;
  models: ModelOptionView[];
  gateRules: string[];
  /** The error of a field of this unit, for example "ports.uplink". */
  errors: (field: string) => string | undefined;
  onChange: (unit: UnitForm) => void;
  onRemove: () => void;
  onBlur: (field: string) => void;
}) {
  const id = `unit-${unit.id}`;
  const name = `unit ${unit.index || number + 1}`;
  const set = (change: Partial<UnitForm>) => onChange({ ...unit, ...change });
  const setGate = (change: Partial<UnitForm["gate"]>) => set({ gate: { ...unit.gate, ...change } });
  const portCount = models.find((m) => m.model === unit.model)?.portCount ?? 0;
  return (
    <Card role="group" aria-label={`Unit ${unit.index || number + 1}`} data-testid="unit-block">
      <CardHeader className="flex items-center justify-between gap-2">
        <CardTitle>Unit {unit.index || number + 1}</CardTitle>
        <Button type="button" variant="ghost" size="sm" onClick={onRemove}>
          <Trash2 /> Remove unit
        </Button>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="grid gap-x-4 gap-y-1 sm:grid-cols-[8rem_1fr]">
          <Field
            id={`${id}-index`}
            label="Index"
            inputMode="numeric"
            readOnly={unit.stored}
            className={unit.stored ? "[&_input]:text-muted-foreground" : undefined}
            help={unit.stored ? "Cannot change." : undefined}
            value={unit.index}
            error={errors("index")}
            onChange={(index) => set({ index })}
            onBlur={() => onBlur("index")}
          />
          <ModelSelect
            id={`${id}-model`}
            models={models}
            unitLabel={name}
            value={unit.model}
            error={errors("model")}
            onChange={(model) =>
              set({
                model,
                accessPoint: models.find((m) => m.model === model)?.accessPoint ?? false,
              })
            }
          />
        </div>
        <div className="grid gap-x-4 gap-y-4 sm:grid-cols-2">
          <AutoField
            id={`${id}-mac`}
            label="MAC address"
            unitLabel={name}
            auto={unit.macAuto}
            value={unit.mac}
            placeholder="02:3a:5e:01:c4:9d"
            error={errors("mac")}
            onChange={(macAuto, mac) => set({ macAuto, mac })}
            onBlur={() => onBlur("mac")}
          />
          <AutoField
            id={`${id}-serial`}
            label="Serial"
            unitLabel={name}
            auto={unit.serialAuto}
            value={unit.serial}
            placeholder="At most 12 characters"
            error={errors("serial")}
            onChange={(serialAuto, serial) => set({ serialAuto, serial })}
            onBlur={() => onBlur("serial")}
          />
        </div>

        {unit.accessPoint ? (
          <p className="border-t pt-3 text-sm text-muted-foreground">
            A wireless access point has no port settings. Wireless units are experimental.
          </p>
        ) : (
          <div className="border-t pt-3">
            <h3 className="mb-2 text-sm font-semibold">Ports</h3>
            <PortEditor
              id={`${id}-ports`}
              value={unit.ports}
              portCount={portCount}
              unitLabel={name}
              onChange={(ports) => set({ ports })}
              errors={{
                uplink: errors("ports.uplink"),
                protected: errors("ports.protected"),
                map: errors("ports.map"),
              }}
            />
          </div>
        )}

        <fieldset className="space-y-3 border-t pt-3">
          <legend className="sr-only">Safety gate of {name}</legend>
          <h3 className="text-sm font-semibold" aria-hidden>
            Safety gate
          </h3>
          <div className="space-y-1">
            <div className="flex items-center gap-2">
              <Switch
                id={`${id}-gate`}
                checked={unit.gate.enabled}
                onCheckedChange={(enabled) => setGate({ enabled })}
                aria-describedby={`${id}-gate-help`}
              />
              <Label htmlFor={`${id}-gate`}>Hold risky plans for approval</Label>
            </div>
            <p
              id={`${id}-gate-help`}
              className={unit.gate.enabled ? "sr-only" : "text-xs font-medium text-warning"}
            >
              {unit.gate.enabled ? "The gate is on." : "Off: every plan applies without approval."}
            </p>
            <FieldMessage id={`${id}-gate-error`} error={errors("gate.enabled")} />
          </div>
          {!unit.accessPoint && (
            <Field
              id={`${id}-max-ports`}
              label="Maximum changed ports"
              inputMode="numeric"
              className="max-w-48"
              value={unit.gate.maxPorts}
              error={errors("gate.max_ports")}
              onChange={(maxPorts) => setGate({ maxPorts })}
              onBlur={() => onBlur("gate.max_ports")}
            />
          )}
          <div className="space-y-1.5">
            <p className="text-sm font-medium">Auto approve</p>
            <p className="text-xs font-medium text-warning">
              A selected rule applies its plans without approval.
            </p>
            <ul className="space-y-2">
              {[...new Set([...gateRules, ...unit.gate.autoApprove])].map((rule) => (
                <li key={rule} className="flex items-start gap-2">
                  <input
                    id={`${id}-rule-${rule}`}
                    type="checkbox"
                    className="mt-0.5 size-4 shrink-0 accent-primary"
                    aria-describedby={`${id}-rule-${rule}-help`}
                    checked={unit.gate.autoApprove.includes(rule)}
                    onChange={(e) =>
                      setGate({
                        autoApprove: e.target.checked
                          ? [...unit.gate.autoApprove, rule]
                          : unit.gate.autoApprove.filter((r) => r !== rule),
                      })
                    }
                  />
                  <div>
                    <Label htmlFor={`${id}-rule-${rule}`} className="font-mono text-xs">
                      {rule}
                    </Label>
                    <p id={`${id}-rule-${rule}-help`} className="text-xs text-muted-foreground">
                      {RULE_TEXT[rule] ?? "A rule of the safety gate."}
                    </p>
                  </div>
                </li>
              ))}
            </ul>
            <FieldMessage id={`${id}-auto-error`} error={errors("gate.auto_approve")} />
          </div>
        </fieldset>
      </CardContent>
    </Card>
  );
}
