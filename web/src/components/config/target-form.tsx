// SPDX-License-Identifier: BSD-2-Clause
// The form of one target, for create and edit. It owns its values and its etag: nothing from the
// server replaces them until the user asks for it.
import { Code, ConnectError } from "@connectrpc/connect";
import { useForm, useSelector } from "@tanstack/react-form";
import { AlertCircle, Plus } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useBlocker, useNavigate } from "react-router";
import { toast } from "sonner";
import { useCreateTarget, useUpdateTarget } from "@/api/hooks";
import { ConfirmChangesDialog } from "@/components/config/confirm-changes-dialog";
import { Field, FieldMessage, SecretField } from "@/components/config/fields";
import { OptionsEditor } from "@/components/config/options-editor";
import { SlowNote } from "@/components/config/slow-note";
import { UnitBlock } from "@/components/config/unit-block";
import { LeaveDialog } from "@/components/leave-dialog";
import { NativeSelect } from "@/components/native-select";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  ConfirmationRequiredSchema,
  type SafetyChange,
  type TargetSpec,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { serverErrors, validateForm, type FieldErrors } from "@/lib/config-errors";
import {
  isChanged,
  newUnit,
  nextIndex,
  toSpec,
  withoutSecrets,
  type TargetForm,
} from "@/lib/config-form";
import { errorMessage } from "@/lib/errors";
import type { ConfigOptionsView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";
import { useUnsavedStore } from "@/stores/unsaved";

export interface TargetSource {
  initial: TargetForm;
  /** Etag of the loaded target; null for a new one. */
  etag: string | null;
  /** Why the loaded target cannot start; empty when it runs. */
  problem: string;
}

/** The part of the form that a field path names, to see if the user changed it. */
function fieldValue(f: TargetForm, path: string): string {
  const unit = /^units\[(\d+)\]\.?(.*)$/.exec(path);
  if (unit) {
    const u = f.units[Number(unit[1])];
    if (!u) return "";
    const parts: Record<string, unknown> = {
      index: u.index,
      model: u.model,
      mac: [u.macAuto, u.mac],
      serial: [u.serialAuto, u.serial],
      "ports.uplink": [u.model, u.ports.uplink],
      "ports.protected": [u.model, u.ports.uplink, u.ports.protected],
      "ports.map": [u.ports.mapOn, u.ports.map, u.ports.uplink],
      "gate.max_ports": u.gate.maxPorts,
    };
    return JSON.stringify([u.id, parts[unit[2]!] ?? u]);
  }
  if (path.startsWith("options.")) {
    return JSON.stringify(f.options.find((o) => o.name.trim() === path.slice(8)) ?? null);
  }
  switch (path) {
    case "username":
      return JSON.stringify([f.usernameMode, f.username, f.usernameEnv]);
    case "unhealthy_after":
      return f.unhealthyAfter;
    case "units":
      return JSON.stringify(f.units.map((u) => [u.id, u.index]));
    default:
      return JSON.stringify((f as unknown as Record<string, unknown>)[path]);
  }
}

interface ServerError {
  lines: string[];
  fields: FieldErrors;
  /** The values of the refused request. A field error goes away when the field changes. */
  sent: TargetForm;
  /** No answer came, so the target can be saved or not. */
  unknown?: boolean;
}

/** The codes of a request without an answer of unibridge, for example a timeout of a proxy. */
const NO_ANSWER = new Set([Code.Unavailable, Code.Unknown]);

function Section({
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

export function TargetFormView({
  source,
  options,
  onReload,
}: {
  source: TargetSource;
  options: ConfigOptionsView;
  /** Loads the current version of the target into a new form. */
  onReload: () => Promise<void>;
}) {
  const create = source.etag === null;
  const navigate = useNavigate();
  const createTarget = useCreateTarget();
  const updateTarget = useUpdateTarget();
  const form = useForm({ defaultValues: source.initial });
  const values = useSelector(form.store, (s) => s.values);

  const [submitted, setSubmitted] = useState(false);
  const [touched, setTouched] = useState<ReadonlySet<string>>(new Set());
  const [server, setServer] = useState<ServerError | null>(null);
  const [conflict, setConflict] = useState<"changed" | "deleted" | null>(null);
  const [confirm, setConfirm] = useState<{ spec: TargetSpec; changes: SafetyChange[] } | null>(
    null,
  );
  const [pending, setPending] = useState(false);
  const [reloading, setReloading] = useState(false);
  /** Grows when the first error must get the focus. */
  const [focusRequest, setFocusRequest] = useState(0);
  /** A save got no answer, so a newer version can be the user's own. */
  const [maybeSaved, setMaybeSaved] = useState(false);
  const saved = useRef(false);
  const mounted = useRef(false);
  const formRef = useRef<HTMLFormElement>(null);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      // Typed secrets must not outlive the page.
      form.reset();
    };
  }, [form]);

  const before = useMemo(() => toSpec(source.initial), [source.initial]);
  const dirty = isChanged(source.initial, values);
  // A save without a change starts a target with a problem again.
  const savable = dirty || source.problem !== "";
  const client = validateForm(values, {
    create,
    initial: source.initial,
    portCounts: new Map(options.models.map((m) => [m.model, m.portCount])),
  });

  function error(path: string): string | undefined {
    const fromServer = server?.fields[path];
    if (fromServer && fieldValue(server.sent, path) === fieldValue(values, path)) {
      // The path is next to the field already.
      return fromServer
        .replace(/^[a-z_[\]0-9.-]+: /gm, "")
        .replace(/^[a-z](?=[a-z]* )/gm, (c) => c.toUpperCase());
    }
    return submitted || touched.has(path) ? client[path] : undefined;
  }
  const touch = (path: string) => setTouched((t) => new Set(t).add(path));

  // Ask before leaving with unsaved changes. A session that ended must not be held here.
  const blocker = useBlocker(
    useCallback(
      ({ currentLocation, nextLocation }) =>
        (dirty || pending) &&
        !saved.current &&
        useAuthStore.getState().status === "authenticated" &&
        currentLocation.pathname + currentLocation.search !==
          nextLocation.pathname + nextLocation.search,
      [dirty, pending],
    ),
  );
  const unsaved = pending ? "saving" : dirty ? "edits" : null;
  const setUnsaved = useUnsavedStore((s) => s.setUnsaved);
  useEffect(() => {
    setUnsaved(unsaved);
    return () => setUnsaved(null);
  }, [unsaved, setUnsaved]);
  useEffect(() => {
    if (!unsaved) return;
    const warn = (e: BeforeUnloadEvent) => {
      if (!saved.current) e.preventDefault();
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [unsaved]);

  useEffect(() => {
    if (focusRequest === 0) return;
    const root = formRef.current;
    const invalid = root?.querySelector<HTMLElement>(
      '[aria-invalid="true"], [data-invalid="true"]',
    );
    const target = invalid ?? root?.querySelector<HTMLElement>('[data-testid="save-errors"]');
    target?.focus({ preventScroll: true });
    target?.scrollIntoView({ block: "center" });
  }, [focusRequest]);

  /** `again` is the request that the server wants to be confirmed. */
  async function save(again?: TargetSpec) {
    setSubmitted(true);
    setServer(null);
    if (!again && Object.keys(client).length > 0) {
      setFocusRequest((n) => n + 1);
      return;
    }
    const spec = again ?? toSpec(values);
    const sent = values;
    setPending(true);
    try {
      if (source.etag === null) {
        await createTarget.mutateAsync({ spec, confirmed: !!again });
      } else {
        await updateTarget.mutateAsync({ spec, etag: source.etag, confirmed: !!again });
      }
      saved.current = true;
      // The typed secrets are not needed any more.
      form.reset(withoutSecrets(sent), { keepDefaultValues: true });
      setConfirm(null);
      toast.success(`Target ${spec.name} ${create ? "created" : "saved"}.`);
      // The user can be on another page already.
      if (mounted.current) void navigate("/config");
    } catch (e) {
      setConfirm(null);
      const err = ConnectError.from(e);
      const detail = err.findDetails(ConfirmationRequiredSchema)[0];
      const unknown = NO_ANSWER.has(err.code);
      if (err.code === Code.Unauthenticated) {
        // Takes the place of the general message.
        toast.error(`Your session expired. Target ${spec.name} was not saved. Sign in again.`, {
          id: "session-expired",
          duration: 15_000,
        });
        return;
      }
      if (!mounted.current) {
        const why = detail ? "The changes need a confirmation." : errorMessage(e);
        toast.error(
          unknown
            ? `No answer from the server: it is not known if target ${spec.name} was saved.`
            : `Target ${spec.name} was not saved. ${why}`,
        );
        return;
      }
      if (unknown) setMaybeSaved(true);
      if (!again && err.code === Code.FailedPrecondition && detail) {
        setConfirm({ spec, changes: detail.changes });
        return;
      }
      if (err.code === Code.Aborted) setConflict("changed");
      else if (err.code === Code.NotFound) setConflict("deleted");
      else if (err.code === Code.InvalidArgument) {
        setServer({ ...serverErrors(err.rawMessage), sent });
      } else if (err.code === Code.AlreadyExists) {
        setServer({ lines: [err.rawMessage], fields: { name: err.rawMessage }, sent });
      } else setServer({ lines: [errorMessage(e)], fields: {}, sent, unknown });
      setFocusRequest((n) => n + 1);
    } finally {
      // Drops the request with its secrets from the mutation.
      createTarget.reset();
      updateTarget.reset();
      setPending(false);
    }
  }

  async function reload() {
    setReloading(true);
    try {
      await onReload();
    } catch (e) {
      toast.error(`Could not load the target: ${errorMessage(e)}`);
    } finally {
      setReloading(false);
    }
  }

  const driver = options.drivers.find((d) => d.name === values.driver);

  return (
    <>
      <form
        ref={formRef}
        noValidate
        aria-label={create ? "New target" : `Target ${source.initial.name}`}
        onSubmit={(e) => {
          e.preventDefault();
          if (savable && !pending && !conflict) void save();
        }}
      >
        <fieldset disabled={pending} className="min-w-0 space-y-4 pb-4">
          {source.problem && (
            <Alert variant="destructive" data-testid="target-problem">
              <AlertCircle />
              <AlertTitle>The target cannot start</AlertTitle>
              <AlertDescription className="break-words whitespace-pre-line">
                {source.problem}
              </AlertDescription>
            </Alert>
          )}
          <Section title="Device">
            {create ? (
              <form.Field name="name">
                {(field) => (
                  <Field
                    id="target-name"
                    label="Name"
                    help="a-z, 0-9, _ and -. The name cannot change later."
                    value={field.state.value}
                    error={error("name")}
                    onChange={field.handleChange}
                    onBlur={() => touch("name")}
                  />
                )}
              </form.Field>
            ) : (
              <Field
                id="target-name"
                label="Name"
                help="The name cannot change: the unit ids contain it."
                readOnly
                className="[&_input]:text-muted-foreground"
                value={values.name}
                error={error("name")}
                onChange={() => {}}
              />
            )}
            <form.Field name="driver">
              {(field) => (
                <div className="space-y-1">
                  <Label htmlFor="target-driver">Driver</Label>
                  <NativeSelect
                    id="target-driver"
                    className="block"
                    aria-invalid={!!error("driver")}
                    aria-describedby="target-driver-help target-driver-error"
                    value={field.state.value}
                    onChange={(e) => field.handleChange(e.target.value)}
                  >
                    {!driver && (
                      <option value={field.state.value}>
                        {field.state.value || "Select a driver"}
                      </option>
                    )}
                    {options.drivers.map((d) => (
                      <option key={d.name} value={d.name}>
                        {d.name}
                      </option>
                    ))}
                  </NativeSelect>
                  <p id="target-driver-help" className="text-xs text-muted-foreground">
                    {driver?.description}
                  </p>
                  <FieldMessage id="target-driver-error" error={error("driver")} />
                </div>
              )}
            </form.Field>
            <form.Field name="address">
              {(field) => (
                <Field
                  id="target-address"
                  label="Address"
                  value={field.state.value}
                  error={error("address")}
                  onChange={field.handleChange}
                  onBlur={() => touch("address")}
                />
              )}
            </form.Field>
          </Section>

          <Section title="Credentials">
            <div className="space-y-1">
              <Label htmlFor="target-username">Username</Label>
              <div className="flex flex-col gap-2 sm:flex-row">
                <form.Field name="usernameMode">
                  {(field) => (
                    <NativeSelect
                      aria-label="Username source"
                      value={field.state.value}
                      onChange={(e) => field.handleChange(e.target.value as "text" | "env")}
                    >
                      <option value="text">Text</option>
                      <option value="env">Environment variable</option>
                    </NativeSelect>
                  )}
                </form.Field>
                <div className="min-w-0 flex-1">
                  <form.Field
                    key={values.usernameMode}
                    name={values.usernameMode === "env" ? "usernameEnv" : "username"}
                  >
                    {(field) => (
                      <Input
                        id="target-username"
                        className={values.usernameMode === "env" ? "font-mono" : undefined}
                        placeholder={values.usernameMode === "env" ? "VARIABLE_NAME" : undefined}
                        autoComplete="off"
                        autoCapitalize="none"
                        spellCheck={false}
                        aria-invalid={!!error("username")}
                        aria-describedby="target-username-error"
                        value={field.state.value}
                        onChange={(e) => field.handleChange(e.target.value)}
                        onBlur={() => touch("username")}
                      />
                    )}
                  </form.Field>
                </div>
              </div>
              <FieldMessage id="target-username-error" error={error("username")} />
            </div>
            <form.Field name="password">
              {(field) => (
                <SecretField
                  id="target-password"
                  label="Password"
                  noun="password"
                  optional
                  value={field.state.value}
                  error={error("password")}
                  onChange={field.handleChange}
                  onBlur={() => touch("password")}
                />
              )}
            </form.Field>
          </Section>

          <Section title="Options" description="Settings of the driver.">
            <form.Field name="options">
              {(field) => (
                <OptionsEditor
                  options={field.state.value}
                  onChange={field.handleChange}
                  errors={(name) => error(`options.${name}`)}
                  onBlur={(name) => touch(`options.${name}`)}
                />
              )}
            </form.Field>
            <FieldMessage id="target-options-error" error={error("options")} />
          </Section>

          <Section title="Advanced">
            <div className="grid gap-x-4 gap-y-1 sm:grid-cols-2">
              <form.Field name="poll">
                {(field) => (
                  <Field
                    id="target-poll"
                    label="Poll interval (seconds)"
                    inputMode="decimal"
                    value={field.state.value}
                    error={error("poll")}
                    onChange={field.handleChange}
                    onBlur={() => touch("poll")}
                  />
                )}
              </form.Field>
              <form.Field name="unhealthyAfter">
                {(field) => (
                  <Field
                    id="target-unhealthy"
                    label="Unhealthy after (failed polls)"
                    inputMode="numeric"
                    value={field.state.value}
                    error={error("unhealthy_after")}
                    onChange={field.handleChange}
                    onBlur={() => touch("unhealthy_after")}
                  />
                )}
              </form.Field>
            </div>
          </Section>

          <form.Field name="units">
            {(field) => (
              <section aria-labelledby="units-heading" className="space-y-3">
                <h2 id="units-heading" className="text-base font-semibold">
                  Units
                </h2>
                {field.state.value.map((unit, i) => (
                  <UnitBlock
                    key={unit.id}
                    unit={unit}
                    number={i}
                    models={options.models}
                    gateRules={options.gateRules}
                    errors={(name) => error(`units[${i}].${name}`)}
                    onBlur={(name) => touch(`units[${i}].${name}`)}
                    onChange={(next) =>
                      field.handleChange(
                        field.state.value.map((u) => (u.id === next.id ? next : u)),
                      )
                    }
                    onRemove={() =>
                      field.handleChange(field.state.value.filter((u) => u.id !== unit.id))
                    }
                  />
                ))}
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-invalid={error("units") ? true : undefined}
                  onClick={() => {
                    const units = field.state.value;
                    const last = units.at(-1);
                    field.handleChange([
                      ...units,
                      newUnit(nextIndex(units), last?.model, last?.accessPoint),
                    ]);
                  }}
                >
                  <Plus /> Add unit
                </Button>
                <FieldMessage id="target-units-error" error={error("units")} />
              </section>
            )}
          </form.Field>
        </fieldset>

        <div
          data-testid="save-bar"
          className="sticky bottom-0 z-10 -mx-3 -mb-3 space-y-2 border-t bg-background p-3 sm:-mx-px sm:-mb-5 sm:px-px"
        >
          {conflict && (
            <Alert variant="destructive" data-testid="save-errors" tabIndex={-1}>
              <AlertCircle />
              <AlertTitle>
                {maybeSaved
                  ? `This target ${conflict === "deleted" ? "does not exist any more" : "changed after you opened it"}. Your save without an answer can be the reason.`
                  : `Someone else ${conflict === "deleted" ? "deleted" : "changed"} this target after you opened it. Your changes are not saved.`}
              </AlertTitle>
              {conflict === "changed" && (
                <AlertDescription className="space-y-2">
                  <p className="!mb-0">
                    The new version replaces your edits. Copy the values that you want to keep
                    first.
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={reloading}
                    onClick={() => void reload()}
                  >
                    Load the new version
                  </Button>
                </AlertDescription>
              )}
            </Alert>
          )}
          {server && (
            <Alert variant="destructive" data-testid="save-errors" tabIndex={-1}>
              <AlertCircle />
              <AlertTitle>
                {server.unknown
                  ? "It is not known if the target was saved"
                  : "The target was not saved"}
              </AlertTitle>
              <AlertDescription className="max-h-32 overflow-y-auto break-words">
                <ul>
                  {server.lines.map((l) => (
                    <li key={l}>{l}</li>
                  ))}
                </ul>
                {server.unknown && (
                  <p className="!mb-0">
                    {create
                      ? "Look at the list of targets before you save again."
                      : "You can save again. If the first save worked, you see that the target changed."}
                  </p>
                )}
              </AlertDescription>
            </Alert>
          )}
          {submitted && !server && Object.keys(client).length > 0 && (
            <p role="alert" className="text-sm text-destructive">
              Correct the marked fields.
            </p>
          )}
          <div className="flex flex-wrap items-center justify-end gap-2">
            <div className="mr-auto min-w-0">
              <SlowNote pending={pending && !confirm} />
              {dirty && !pending && (
                <p className="text-xs text-muted-foreground">Unsaved changes</p>
              )}
            </div>
            <Button
              type="button"
              variant="outline"
              disabled={pending}
              onClick={() => void navigate("/config")}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={!savable || pending || conflict !== null}>
              {pending ? "Saving..." : "Save"}
            </Button>
          </div>
        </div>
      </form>

      <ConfirmChangesDialog
        target={create ? values.name.trim() : source.initial.name}
        request={confirm}
        before={create ? undefined : before}
        pending={pending}
        onCancel={() => setConfirm(null)}
        onConfirm={() => confirm && void save(confirm.spec)}
      />

      <LeaveDialog
        open={blocker.state === "blocked"}
        saving={pending}
        action="Leave"
        onStay={() => blocker.reset?.()}
        onLeave={() => blocker.proceed?.()}
      />
    </>
  );
}
