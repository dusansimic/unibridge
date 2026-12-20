// SPDX-License-Identifier: BSD-2-Clause
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

/** A labelled input with an inline error, wired for screen readers. */
export function TextField({
  id,
  label,
  error,
  value,
  onChange,
  onBlur,
  ...rest
}: {
  id: string;
  label: string;
  error?: string;
  value: string;
  onChange: (v: string) => void;
  onBlur?: () => void;
} & Omit<React.ComponentProps<"input">, "onChange" | "value" | "id">) {
  return (
    <div className="space-y-1">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        name={id}
        value={value}
        aria-invalid={!!error}
        aria-describedby={`${id}-error`}
        onBlur={onBlur}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
      {/* Space is always reserved so an error appearing on blur never shifts the layout. */}
      <p id={`${id}-error`} className="min-h-4 text-xs text-destructive">
        {error}
      </p>
    </div>
  );
}
