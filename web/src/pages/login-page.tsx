// SPDX-License-Identifier: BSD-2-Clause
import { useTransport } from "@connectrpc/connect-query";
import { useForm, useStore } from "@tanstack/react-form";
import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { LogoMark } from "@/components/logo";
import { ThemeToggle } from "@/components/theme-toggle";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { TextField } from "@/components/form-field";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { login, safeNextPath } from "@/lib/auth";
import { loginErrorMessage } from "@/lib/errors";
import { trimUsername, validateLoginPassword, validateUsername } from "@/lib/validation";
import { useAuthStore } from "@/stores/auth";

const FIELDS = ["username", "password"] as const;

const validators = {
  username: (value: string) => validateUsername(trimUsername(value)),
  password: validateLoginPassword,
};

function input(form: HTMLFormElement, name: string): HTMLInputElement | undefined {
  const el = form.elements.namedItem(name);
  return el instanceof HTMLInputElement ? el : undefined;
}

/** On a short screen the message is below the visible part of the page. */
function showOnMount(el: HTMLElement | null) {
  el?.scrollIntoView({ block: "nearest" });
}

export function LoginPage() {
  const setUser = useAuthStore((s) => s.setUser);
  const navigate = useNavigate();
  const transport = useTransport();
  const [params] = useSearchParams();
  const next = safeNextPath(params.get("next"));
  useDocumentTitle("Sign in");
  const [error, setError] = useState<string | null>(null);

  const form = useForm({
    defaultValues: { username: "", password: "" },
    onSubmit: async ({ value }) => {
      try {
        const user = await login(transport, {
          username: trimUsername(value.username),
          password: value.password,
        });
        setUser(user);
        void navigate(next, { replace: true });
      } catch (e) {
        setError(loginErrorMessage(e));
      }
    },
  });

  const submitting = useStore(form.store, (s) => s.isSubmitting);

  // A password manager can fill an input without the events that React needs. Copy the values from the
  // inputs before the form uses them, and before a render writes the old state back into the inputs.
  const readInputs = (el: HTMLFormElement) => {
    for (const name of FIELDS) {
      const value = input(el, name)?.value;
      if (value !== undefined && value !== form.getFieldValue(name)) {
        form.setFieldValue(name, value);
      }
    }
  };

  const submit = async (el: HTMLFormElement) => {
    if (form.state.isSubmitting) return;
    setError(null);
    readInputs(el);
    const { values } = form.state;
    const invalid = FIELDS.find((name) => validators[name](values[name]));
    await form.handleSubmit();
    if (invalid) input(el, invalid)?.focus();
  };

  return (
    <div className="relative flex min-h-svh flex-col items-center justify-center overflow-hidden bg-background p-4">
      <div
        aria-hidden
        className="login-backdrop pointer-events-none absolute inset-0"
        data-testid="login-backdrop"
      />
      <div className="absolute top-3 right-3 z-10">
        <ThemeToggle />
      </div>
      <div className="relative mb-6 flex flex-col items-center gap-3 text-center">
        <LogoMark className="size-14 rounded-2xl shadow-lg shadow-primary/25" />
        <div>
          <p className="text-2xl font-semibold tracking-tight">unibridge</p>
          <p className="text-sm text-muted-foreground">Switch management bridge</p>
        </div>
      </div>
      <Card className="relative w-full max-w-sm gap-5 py-6 shadow-xl shadow-black/5">
        <CardHeader className="px-6">
          <CardTitle className="text-lg">Sign in</CardTitle>
          <CardDescription>Use your unibridge admin account.</CardDescription>
        </CardHeader>
        <CardContent className="px-6">
          <form
            noValidate
            data-submitting={submitting}
            className="space-y-2"
            onSubmit={(e) => {
              e.preventDefault();
              e.stopPropagation();
              void submit(e.currentTarget);
            }}
            onBlurCapture={(e) => readInputs(e.currentTarget)}
          >
            <form.Field
              name="username"
              validators={{ onChange: ({ value }) => validators.username(value) }}
            >
              {(field) => (
                <TextField
                  id="username"
                  label="Username"
                  autoComplete="username"
                  autoFocus
                  value={field.state.value}
                  error={
                    field.state.meta.isTouched ? validators.username(field.state.value) : undefined
                  }
                  onChange={field.handleChange}
                  onBlur={field.handleBlur}
                />
              )}
            </form.Field>
            <form.Field
              name="password"
              validators={{ onChange: ({ value }) => validators.password(value) }}
            >
              {(field) => (
                <TextField
                  id="password"
                  label="Password"
                  type="password"
                  autoComplete="current-password"
                  value={field.state.value}
                  error={
                    field.state.meta.isTouched ? validators.password(field.state.value) : undefined
                  }
                  onChange={field.handleChange}
                  onBlur={field.handleBlur}
                />
              )}
            </form.Field>
            <form.Subscribe
              selector={(s) => FIELDS.every((name) => !validators[name](s.values[name]))}
            >
              {(valid) => (
                // Not the `disabled` attribute: with it the browser ignores Enter, and a login that a
                // password manager filled without events could not be sent. submit() checks again.
                // An autofilled password makes it look enabled even before the page can read the value,
                // unless a field has an error or a request runs.
                <Button
                  type="submit"
                  className="mt-2 w-full aria-disabled:opacity-50 [form:has(#password:autofill):not([data-submitting=true],:has([aria-invalid=true]))_&]:opacity-100 aria-disabled:hover:bg-primary aria-disabled:active:translate-y-0"
                  aria-disabled={submitting || !valid}
                >
                  {submitting ? "Signing in..." : "Sign in"}
                </Button>
              )}
            </form.Subscribe>
          </form>
        </CardContent>
      </Card>
      {/* Space is always reserved so an error never moves the form. */}
      <div className="relative mt-3 min-h-16 w-full max-w-sm">
        {error && (
          <Alert variant="destructive" ref={showOnMount} className="scroll-mb-4">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}
      </div>
    </div>
  );
}
