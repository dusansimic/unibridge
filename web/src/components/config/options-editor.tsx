// SPDX-License-Identifier: BSD-2-Clause
// The driver options of a target: rows of name and value. A secret value is stored or comes from
// an environment variable.
import { Plus, Trash2 } from "lucide-react";
import { FieldMessage, SecretField } from "@/components/config/fields";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { emptyOption, SECRET_NAME_PATTERN, type OptionForm } from "@/lib/config-form";

/** Makes the row secret or plain. A typed value does not move from a secret to a plain field. */
function withSecret(o: OptionForm, secret: boolean): OptionForm {
  if (!secret) {
    return { ...o, secret, value: o.loadedValue, secretValue: { ...o.secretValue, value: "" } };
  }
  const s = o.secretValue;
  return {
    ...o,
    secret,
    value: "",
    secretValue: s.mode !== "env" && !s.hasStored ? { ...s, mode: "stored", value: o.value } : s,
  };
}

function withName(o: OptionForm, name: string): OptionForm {
  const next = { ...o, name };
  // Only when the name starts to look secret, so that the user can turn the switch off.
  const nowSecret = SECRET_NAME_PATTERN.test(name) && !SECRET_NAME_PATTERN.test(o.name);
  return nowSecret && !o.secret ? withSecret(next, true) : next;
}

export function OptionsEditor({
  options,
  onChange,
  errors,
  onBlur,
}: {
  options: OptionForm[];
  onChange: (options: OptionForm[]) => void;
  /** The error of the option with this name. */
  errors: (name: string) => string | undefined;
  onBlur: (name: string) => void;
}) {
  const set = (id: number, next: OptionForm) =>
    onChange(options.map((o) => (o.id === id ? next : o)));
  return (
    <div className="space-y-3">
      {options.length === 0 && <p className="text-sm text-muted-foreground">No options.</p>}
      {options.map((o, i) => {
        const id = `option-${o.id}`;
        const name = o.name.trim();
        const error = errors(name);
        const label = name || `option ${i + 1}`;
        // The server stores the value under the name, so a rename would lose it.
        const locked = o.secretValue.hasStored;
        return (
          <div
            key={o.id}
            role="group"
            aria-label={`Option ${label}`}
            data-testid="option-row"
            className="space-y-2 rounded-lg border p-3"
          >
            <div className="flex flex-wrap items-end gap-x-3 gap-y-2">
              <div className="min-w-40 flex-1 space-y-1">
                <Label htmlFor={`${id}-name`}>Name</Label>
                <Input
                  id={`${id}-name`}
                  className="font-mono"
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  readOnly={locked}
                  title={locked ? "To rename it, remove it and add a new option" : undefined}
                  value={o.name}
                  aria-invalid={!!error && !o.secret}
                  aria-describedby={`${id}-error`}
                  onChange={(e) => set(o.id, withName(o, e.target.value))}
                  onBlur={() => onBlur(name)}
                />
              </div>
              <div className="flex h-8 items-center gap-2">
                <Switch
                  id={`${id}-secret`}
                  checked={o.secret}
                  onCheckedChange={(secret) => set(o.id, withSecret(o, secret))}
                />
                <Label htmlFor={`${id}-secret`}>Secret</Label>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={`Remove ${label}`}
                onClick={() => onChange(options.filter((x) => x.id !== o.id))}
              >
                <Trash2 />
              </Button>
            </div>
            {o.secret ? (
              <SecretField
                id={`${id}-value`}
                label={`Value of ${label}`}
                noun="value"
                value={o.secretValue}
                error={error}
                onChange={(secretValue) => set(o.id, { ...o, secretValue })}
                onBlur={() => onBlur(name)}
              />
            ) : (
              <div className="space-y-1">
                <Label htmlFor={`${id}-value`}>Value of {label}</Label>
                <Input
                  id={`${id}-value`}
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  value={o.value}
                  aria-invalid={!!error}
                  aria-describedby={`${id}-error`}
                  onChange={(e) => set(o.id, { ...o, value: e.target.value })}
                  onBlur={() => onBlur(name)}
                />
                {o.secretValue.hasStored && (
                  <p className="text-xs font-medium text-warning">
                    Not saved yet: the stored value is removed.
                  </p>
                )}
                <FieldMessage id={`${id}-error`} error={error} />
              </div>
            )}
          </div>
        );
      })}
      <Button
        type="button"
        variant="outline"
        size="sm"
        onClick={() => onChange([...options, emptyOption()])}
      >
        <Plus /> Add option
      </Button>
    </div>
  );
}
