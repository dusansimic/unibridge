// SPDX-License-Identifier: BSD-2-Clause
// Small controls of the config forms.
import { KeyRound } from "lucide-react";
import { NativeSelect } from "@/components/native-select";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { SecretForm, SecretMode } from "@/lib/config-form";
import { cn } from "@/lib/utils";

/** A card of a form with its heading. */
export function Section({
  title,
  description,
  children,
}: {
  title: string;
  description?: string;
  children: React.ReactNode;
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{title}</h2>
        </CardTitle>
        {description && <p className="text-sm text-muted-foreground">{description}</p>}
      </CardHeader>
      <CardContent className="space-y-1">{children}</CardContent>
    </Card>
  );
}

export function FieldMessage({ id, error }: { id: string; error?: string }) {
  return (
    <p id={id} className="min-h-4 text-xs whitespace-pre-line text-destructive">
      {error}
    </p>
  );
}

/** A text input with a label, a help text and an error, wired for screen readers. */
export function Field({
  id,
  label,
  help,
  error,
  value,
  onChange,
  onBlur,
  className,
  ...rest
}: {
  id: string;
  label: string;
  help?: React.ReactNode;
  error?: string;
  value: string;
  onChange: (v: string) => void;
  onBlur?: () => void;
} & Omit<React.ComponentProps<"input">, "onChange" | "value" | "id" | "onBlur">) {
  return (
    <div className={cn("space-y-1", className)}>
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        value={value}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        aria-invalid={!!error}
        aria-describedby={`${help ? `${id}-help ` : ""}${id}-error`}
        onBlur={onBlur}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
      {help && (
        <p id={`${id}-help`} className="text-xs text-muted-foreground">
          {help}
        </p>
      )}
      <FieldMessage id={`${id}-error`} error={error} />
    </div>
  );
}

const MODE_LABEL: Record<SecretMode, string> = {
  none: "None",
  stored: "Stored value",
  env: "Environment variable",
};

function Unsaved({ children, onUndo }: { children: React.ReactNode; onUndo?: () => void }) {
  return (
    <p className="flex flex-wrap items-center gap-x-2 text-xs font-medium text-warning">
      <span>Not saved yet: {children}</span>
      {onUndo && (
        <Button type="button" variant="link" size="xs" className="h-auto p-0" onClick={onUndo}>
          Undo
        </Button>
      )}
    </p>
  );
}

/**
 * A secret: nothing, a stored value or an environment variable. The stored value never comes back
 * from the server, so the field only says that it exists.
 */
export function SecretField({
  id,
  label,
  noun,
  optional,
  value,
  onChange,
  onBlur,
  error,
  help,
}: {
  id: string;
  /** Text below the control. */
  help?: React.ReactNode;
  /** Visible label and accessible name, for example "Password". */
  label: string;
  /** For the sentences, for example "password". */
  noun: string;
  /** True when "None" is a choice. */
  optional?: boolean;
  value: SecretForm;
  onChange: (v: SecretForm) => void;
  onBlur?: () => void;
  error?: string;
}) {
  const modes: SecretMode[] = optional ? ["none", "stored", "env"] : ["stored", "env"];
  const typing = value.mode === "stored" && (!value.hasStored || value.replacing);
  const set = (change: Partial<SecretForm>) => onChange({ ...value, ...change });
  const restore = () => set({ mode: "stored", replacing: false, value: "" });
  const describedBy = `${help ? `${id}-help ` : ""}${id}-error`;
  return (
    <div className="space-y-1.5">
      <div className="space-y-1">
        <Label htmlFor={`${id}-mode`}>{label}</Label>
        <NativeSelect
          id={`${id}-mode`}
          className="block"
          value={value.mode}
          onChange={(e) => set({ mode: e.target.value as SecretMode, replacing: false, value: "" })}
        >
          {modes.map((m) => (
            <option key={m} value={m}>
              {MODE_LABEL[m]}
            </option>
          ))}
        </NativeSelect>
      </div>
      {value.mode === "env" && (
        <Input
          id={id}
          aria-label={`${label}: environment variable name`}
          placeholder="VARIABLE_NAME"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          className="font-mono"
          value={value.env}
          aria-invalid={!!error}
          aria-describedby={describedBy}
          onBlur={onBlur}
          onChange={(e) => set({ env: e.target.value })}
        />
      )}
      {value.mode === "stored" && !typing && (
        <div className="flex flex-wrap items-center gap-2">
          <span className="flex items-center gap-1.5 text-sm">
            <KeyRound className="size-4 text-muted-foreground" aria-hidden />A {noun} is stored
          </span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-invalid={error ? true : undefined}
            aria-label={`Replace the ${noun} of ${label}`}
            onClick={() => set({ replacing: true })}
          >
            Replace
          </Button>
          {optional && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              aria-label={`Remove the ${noun} of ${label}`}
              onClick={() => set({ mode: "none", replacing: false, value: "" })}
            >
              Remove
            </Button>
          )}
        </div>
      )}
      {typing && (
        <div className="flex flex-wrap items-center gap-2">
          <Input
            id={id}
            type="password"
            aria-label={`${label}: new value`}
            placeholder={`New ${noun}`}
            autoComplete="new-password"
            className="min-w-40 flex-1"
            value={value.value}
            aria-invalid={!!error}
            aria-describedby={describedBy}
            onBlur={onBlur}
            onChange={(e) => set({ value: e.target.value })}
          />
          {value.hasStored && (
            <Button type="button" variant="outline" size="sm" onClick={restore}>
              Keep the stored {noun}
            </Button>
          )}
        </div>
      )}
      {value.hasStored && value.replacing && value.mode === "stored" && (
        <Unsaved>the new {noun} replaces the stored one.</Unsaved>
      )}
      {value.hasStored && value.mode === "none" && (
        <Unsaved onUndo={restore}>the stored {noun} is removed.</Unsaved>
      )}
      {value.hasStored && value.mode === "env" && (
        <Unsaved onUndo={restore}>the variable replaces the stored {noun}.</Unsaved>
      )}
      {help && (
        <p id={`${id}-help`} className="text-xs text-muted-foreground">
          {help}
        </p>
      )}
      <FieldMessage id={`${id}-error`} error={error} />
    </div>
  );
}
