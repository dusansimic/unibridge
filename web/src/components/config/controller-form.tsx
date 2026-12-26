// SPDX-License-Identifier: BSD-2-Clause
// The form of the connection to the UniFi controller. It owns its values and its etag, as the
// target form does.
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useForm, useSelector } from "@tanstack/react-form";
import { format } from "date-fns";
import { AlertCircle, CircleCheck } from "lucide-react";
import { Fragment, useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { toast } from "sonner";
import { useControllerCertificate, useSaveController, useTestController } from "@/api/hooks";
import { Field, Section, SecretField } from "@/components/config/fields";
import { SlowNote } from "@/components/config/slow-note";
import { LeaveDialog } from "@/components/leave-dialog";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import type { GetControllerCertificateResponse } from "@/gen/unibridge/admin/v1/admin_pb";
import { useLeaveGuard } from "@/hooks/use-leave-guard";
import type { FieldErrors } from "@/lib/config-errors";
import type { SecretForm } from "@/lib/config-form";
import {
  capitalize,
  controllerChanged,
  controllerErrors,
  displayFingerprint,
  normalizeFingerprint,
  storedKeyBound,
  toApi,
  validateController,
  withoutKey,
  type ControllerForm,
} from "@/lib/controller-form";
import { errorMessage } from "@/lib/errors";

export interface ControllerSource {
  initial: ControllerForm;
  /** Etag of the loaded connection; null when there is none. */
  etag: string | null;
  /** Why the loaded connection cannot be used; empty when it is fine. */
  problem: string;
}

/** A refused request. A field error goes away when the field changes. */
interface Refused {
  message: string;
  fields: FieldErrors;
  sent: ControllerForm;
}

function refused(message: string, sent: ControllerForm): Refused {
  return { message, sent, fields: controllerErrors(message) };
}

function fieldValue(f: ControllerForm, path: string): unknown {
  return path === "api_key" ? f.apiKey : f[path as "url" | "site" | "fingerprint"];
}

type TestState = { sent: ControllerForm } & (
  { version: string; siteName: string } | { error: Refused }
);

type CertificateState = GetControllerCertificateResponse | { error: string } | "loading";

/** The codes of a request without an answer of unibridge, for example a timeout of a proxy. */
const NO_ANSWER = new Set([Code.Unavailable, Code.Unknown]);

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="break-words">{children}</dd>
    </div>
  );
}

function CertificateResult({
  certificate,
  fingerprint,
  onUse,
}: {
  certificate: GetControllerCertificateResponse;
  /** The value of the fingerprint field. */
  fingerprint: string;
  onUse: () => void;
}) {
  const date = (t: GetControllerCertificateResponse["notAfter"]) =>
    t ? format(timestampDate(t), "yyyy-MM-dd") : "unknown";
  const used = normalizeFingerprint(fingerprint) === certificate.fingerprint;
  return (
    <div className="space-y-3 rounded-lg border p-3" data-testid="certificate">
      <dl className="space-y-2">
        <Fact label="SHA-256 fingerprint">
          <span className="font-mono text-xs">
            {/* A long line breaks after a colon. */}
            {displayFingerprint(certificate.fingerprint)
              .split(":")
              .map((pair, i) => (
                <Fragment key={i}>
                  {i > 0 && (
                    <>
                      :<wbr />
                    </>
                  )}
                  {pair}
                </Fragment>
              ))}
          </span>
        </Fact>
        <Fact label="Subject">{certificate.subject}</Fact>
        <Fact label="Issuer">{certificate.issuer}</Fact>
        <Fact label="Valid until">{date(certificate.notAfter)}</Fact>
      </dl>
      <p className="text-xs">
        Compare the fingerprint with the certificate on the console before you use it.
      </p>
      {certificate.trusted && (
        <p className="text-xs text-success">
          The system CAs trust this certificate for this address. A pin is not necessary.
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" variant="outline" size="sm" onClick={onUse}>
          Use this certificate
        </Button>
        {used && (
          <span className="text-xs text-muted-foreground">The fingerprint field has it.</span>
        )}
      </div>
    </div>
  );
}

export function ControllerFormView({
  source,
  onReload,
}: {
  source: ControllerSource;
  /** Loads the current version of the connection into a new form. */
  onReload: () => Promise<void>;
}) {
  const navigate = useNavigate();
  const saveController = useSaveController();
  const testController = useTestController();
  const getCertificate = useControllerCertificate();
  const form = useForm({ defaultValues: source.initial });
  const values = useSelector(form.store, (s) => s.values);

  const [submitted, setSubmitted] = useState(false);
  const [touched, setTouched] = useState<ReadonlySet<string>>(new Set());
  const [server, setServer] = useState<(Refused & { unknown: boolean }) | null>(null);
  const [conflict, setConflict] = useState<"changed" | "deleted" | null>(null);
  const [test, setTest] = useState<TestState | null>(null);
  const [testing, setTesting] = useState(false);
  const [certificate, setCertificate] = useState<CertificateState | null>(null);
  const [pending, setPending] = useState(false);
  const [reloading, setReloading] = useState(false);
  /** Grows when the first error must get the focus. */
  const [focusRequest, setFocusRequest] = useState(0);
  const saved = useRef(false);
  const mounted = useRef(false);
  const formRef = useRef<HTMLFormElement>(null);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      // The typed key must not outlive the page.
      form.reset();
    };
  }, [form]);

  const dirty = controllerChanged(source.initial, values);
  const client = validateController(values, source.initial);
  // The result of a test is for the values of its request.
  const tested = test && test.sent === values ? test : null;

  function error(path: string): string | undefined {
    for (const r of [server, tested && "error" in tested ? tested.error : null]) {
      const message = r?.fields[path];
      if (message && fieldValue(r.sent, path) === fieldValue(values, path)) return message;
    }
    return submitted || touched.has(path) ? client[path] : undefined;
  }
  const touch = (path: string) => setTouched((t) => new Set(t).add(path));

  const blocker = useLeaveGuard(dirty, pending, saved);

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

  /** True when the values can be sent; else the first error gets the focus. */
  function check(): boolean {
    setSubmitted(true);
    setServer(null);
    if (Object.keys(client).length === 0) return true;
    setFocusRequest((n) => n + 1);
    return false;
  }

  async function save() {
    if (!check()) return;
    const sent = values;
    setPending(true);
    try {
      await saveController.mutateAsync({ api: toApi(sent), etag: source.etag ?? "" });
      saved.current = true;
      // The typed key is not needed any more.
      form.reset(withoutKey(sent), { keepDefaultValues: true });
      toast.success("Controller API saved.");
      // The user can be on another page already.
      if (mounted.current) void navigate("/config");
    } catch (e) {
      const err = ConnectError.from(e);
      const unknown = NO_ANSWER.has(err.code);
      if (err.code === Code.Unauthenticated) {
        // Takes the place of the general message.
        toast.error("Your session expired. The Controller API was not saved. Sign in again.", {
          id: "session-expired",
          duration: 15_000,
        });
        return;
      }
      if (!mounted.current) {
        toast.error(
          unknown
            ? "No answer from the server: it is not known if the Controller API was saved."
            : `The Controller API was not saved. ${errorMessage(e)}`,
        );
        return;
      }
      if (err.code === Code.Aborted) setConflict("changed");
      else if (err.code === Code.NotFound) setConflict("deleted");
      else {
        const message = err.code === Code.InvalidArgument ? err.rawMessage : errorMessage(e);
        setServer({ ...refused(message, sent), unknown });
      }
      setFocusRequest((n) => n + 1);
    } finally {
      // Drops the request with the key from the mutation.
      saveController.reset();
      setPending(false);
    }
  }

  async function runTest() {
    if (!check()) return;
    const sent = values;
    setTest(null);
    setTesting(true);
    try {
      const { version, siteName } = await testController.mutateAsync({ api: toApi(sent) });
      setTest({ sent, version, siteName });
    } catch (e) {
      setTest({ sent, error: refused(errorMessage(e), sent) });
    } finally {
      testController.reset();
      setTesting(false);
    }
  }

  async function readCertificate() {
    if (client["url"]) {
      touch("url");
      document.getElementById("controller-url")?.focus();
      return;
    }
    const url = values.url;
    // The address can change while the request runs.
    const show = (c: CertificateState) => {
      if (form.getFieldValue("url") === url) setCertificate(c);
    };
    setCertificate("loading");
    try {
      show(await getCertificate.mutateAsync({ url: url.trim() }));
    } catch (e) {
      // The server names the field: "url: ...".
      show({ error: capitalize(errorMessage(e).replace(/^url: /, "")) });
    }
  }

  async function reload() {
    setReloading(true);
    try {
      await onReload();
    } catch (e) {
      toast.error(`Could not load the connection: ${errorMessage(e)}`);
    } finally {
      setReloading(false);
    }
  }

  // The stored key does not go to another address or certificate: the field asks for the key, and
  // does not offer to keep the stored one.
  const bound = storedKeyBound(source.initial, values);
  const shownKey: SecretForm = bound ? { ...values.apiKey, hasStored: false } : values.apiKey;

  return (
    <>
      <form
        ref={formRef}
        noValidate
        aria-label="Controller API"
        onSubmit={(e) => {
          e.preventDefault();
          if (dirty && !pending && !conflict) void save();
        }}
      >
        <fieldset disabled={pending} className="min-w-0 space-y-4 pb-4">
          {source.problem && (
            <Alert variant="destructive" data-testid="controller-problem">
              <AlertCircle />
              <AlertTitle>The connection cannot be used</AlertTitle>
              <AlertDescription className="break-words whitespace-pre-line">
                {source.problem}
              </AlertDescription>
            </Alert>
          )}
          <Section title="Console">
            <form.Field name="url">
              {(field) => (
                <Field
                  id="controller-url"
                  label="Address"
                  inputMode="url"
                  placeholder="https://192.0.2.1"
                  help="The UniFi OS console. A standalone Network application has no API keys."
                  value={field.state.value}
                  error={error("url")}
                  onChange={(v) => {
                    field.handleChange(v);
                    setCertificate(null);
                  }}
                  onBlur={() => touch("url")}
                />
              )}
            </form.Field>
            <form.Field name="site">
              {(field) => (
                <Field
                  id="controller-site"
                  label="Site"
                  placeholder="default"
                  help="The short name of the UniFi site. Empty means default."
                  value={field.state.value}
                  error={error("site")}
                  onChange={field.handleChange}
                  onBlur={() => touch("site")}
                />
              )}
            </form.Field>
          </Section>

          <Section
            title="API key"
            description="Make it on the console under Integrations, as a local admin. The key has all rights of that admin."
          >
            <form.Field name="apiKey">
              {(field) => (
                <SecretField
                  id="controller-key"
                  label="API key"
                  noun="key"
                  value={shownKey}
                  error={error("api_key")}
                  help={
                    bound && values.apiKey.mode === "stored"
                      ? "Enter the key again: the address or the certificate changed. The stored key only goes to the address that it was saved with."
                      : undefined
                  }
                  onChange={(next) =>
                    field.handleChange(
                      bound
                        ? {
                            ...next,
                            hasStored: values.apiKey.hasStored,
                            // A typed key stays when the address changes back.
                            replacing: next.value !== "",
                          }
                        : next,
                    )
                  }
                  onBlur={() => touch("api_key")}
                />
              )}
            </form.Field>
          </Section>

          <Section
            title="Certificate"
            description="A UniFi console has a self-signed certificate by default. Pin it with its fingerprint."
          >
            <div className="space-y-3 pb-3">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={certificate === "loading"}
                onClick={() => void readCertificate()}
              >
                {certificate === "loading" ? "Reading..." : "Get certificate"}
              </Button>
              <div aria-live="polite" className="empty:sr-only">
                {certificate === null || certificate === "loading" ? null : "error" in
                  certificate ? (
                  <p className="text-sm break-words text-destructive">{certificate.error}</p>
                ) : (
                  <CertificateResult
                    certificate={certificate}
                    fingerprint={values.fingerprint}
                    onUse={() => form.setFieldValue("fingerprint", certificate.fingerprint)}
                  />
                )}
              </div>
            </div>
            <form.Field name="fingerprint">
              {(field) => (
                <Field
                  id="controller-fingerprint"
                  label="Fingerprint (SHA-256)"
                  help="With a fingerprint, unibridge accepts only this certificate. Empty: the system CAs check it."
                  className="[&_input]:font-mono"
                  value={field.state.value}
                  error={error("fingerprint")}
                  onChange={field.handleChange}
                  onBlur={() => touch("fingerprint")}
                />
              )}
            </form.Field>
          </Section>
        </fieldset>

        <div
          data-testid="save-bar"
          className="sticky bottom-0 z-10 -mx-3 -mb-3 space-y-2 border-t bg-background p-3 sm:-mx-px sm:-mb-5 sm:px-px"
        >
          {conflict && (
            <Alert variant="destructive" data-testid="save-errors" tabIndex={-1}>
              <AlertCircle />
              <AlertTitle>
                Someone else {conflict === "deleted" ? "removed" : "changed"} the connection after
                you opened it. Your changes are not saved.
              </AlertTitle>
              <AlertDescription className="space-y-2">
                <p className="!mb-0">
                  The new version replaces your edits. Copy the values that you want to keep first.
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
            </Alert>
          )}
          {server && (
            <Alert variant="destructive" data-testid="save-errors" tabIndex={-1}>
              <AlertCircle />
              <AlertTitle>
                {server.unknown
                  ? "It is not known if the connection was saved"
                  : "The connection was not saved"}
              </AlertTitle>
              <AlertDescription className="max-h-32 overflow-y-auto break-words whitespace-pre-line">
                {server.message}
              </AlertDescription>
            </Alert>
          )}
          <div role="status" className="empty:sr-only">
            {tested && !("error" in tested) && (
              <p
                className="flex items-start gap-2 text-sm break-words text-success"
                data-testid="test-result"
              >
                <CircleCheck className="mt-0.5 size-4 shrink-0" aria-hidden />
                <span className="min-w-0">
                  Connected to site {tested.siteName}. UniFi Network {tested.version}.
                </span>
              </p>
            )}
          </div>
          {tested && "error" in tested && (
            <Alert variant="destructive" data-testid="test-result">
              <AlertCircle />
              <AlertTitle>The test failed</AlertTitle>
              <AlertDescription className="max-h-32 overflow-y-auto break-words whitespace-pre-line">
                {Object.keys(tested.error.fields).length > 0
                  ? "Correct the marked fields."
                  : capitalize(tested.error.message)}
              </AlertDescription>
            </Alert>
          )}
          {submitted && !server && Object.keys(client).length > 0 && (
            <p role="alert" className="text-sm text-destructive">
              Correct the marked fields.
            </p>
          )}
          <div className="flex flex-wrap items-center justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              className="mr-auto"
              disabled={testing || pending}
              onClick={() => void runTest()}
            >
              {testing ? "Testing..." : "Test connection"}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={pending}
              onClick={() => void navigate("/config")}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={!dirty || pending || conflict !== null}>
              {pending ? "Saving..." : "Save"}
            </Button>
          </div>
          <SlowNote pending={pending} />
        </div>
      </form>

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
