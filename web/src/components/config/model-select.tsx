// SPDX-License-Identifier: BSD-2-Clause
// The model of a unit. There are about a hundred of them, so a search filters the list.
import { useState } from "react";
import { FieldMessage } from "@/components/config/fields";
import { NativeSelect } from "@/components/native-select";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { ModelOptionView } from "@/lib/types";

/** From this number of models the list gets a search. */
const SEARCH_FROM = 15;

export function modelText(m: ModelOptionView): string {
  const kind = m.accessPoint
    ? "access point (experimental)"
    : `${m.portCount} ${m.portCount === 1 ? "port" : "ports"}`;
  return `${m.model} · ${m.display} · ${kind}`;
}

export function filterModels(models: ModelOptionView[], query: string): ModelOptionView[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return models;
  return models.filter((m) => {
    const text = modelText(m).toLowerCase();
    return words.every((w) => text.includes(w));
  });
}

export function ModelSelect({
  id,
  models,
  value,
  onChange,
  unitLabel,
  error,
}: {
  id: string;
  models: ModelOptionView[];
  value: string;
  onChange: (model: string) => void;
  unitLabel: string;
  error?: string;
}) {
  const [query, setQuery] = useState("");
  const found = filterModels(models, query);
  const selected = models.find((m) => m.model === value);
  // The selected model stays in the list, else the select would show another one.
  const shown = !selected || found.includes(selected) ? found : [selected, ...found];
  return (
    <div className="space-y-1">
      <Label htmlFor={id}>Model</Label>
      <div className="flex flex-col gap-2 sm:flex-row">
        {models.length > SEARCH_FROM && (
          <Input
            type="search"
            className="sm:w-48"
            aria-label={`Search the models for ${unitLabel}`}
            placeholder="Search models"
            autoComplete="off"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            // Enter would save the whole form.
            onKeyDown={(e) => e.key === "Enter" && e.preventDefault()}
          />
        )}
        <NativeSelect
          id={id}
          className="min-w-0 flex-1"
          aria-invalid={!!error}
          aria-describedby={`${id}-error`}
          value={value}
          onChange={(e) => onChange(e.target.value)}
        >
          {!selected && <option value={value}>{value || "Select a model"}</option>}
          {shown.map((m) => (
            <option key={m.model} value={m.model}>
              {modelText(m)}
            </option>
          ))}
        </NativeSelect>
      </div>
      <p className="sr-only" aria-live="polite">
        {query === "" ? "" : `${found.length} models match`}
      </p>
      <FieldMessage id={`${id}-error`} error={error} />
    </div>
  );
}
