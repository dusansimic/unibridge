// SPDX-License-Identifier: BSD-2-Clause
import { useTransport } from "@connectrpc/connect-query";
import { useForm } from "@tanstack/react-form";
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
import { errorMessage } from "@/lib/errors";
import { fieldError } from "@/lib/validation";
import { useAuthStore } from "@/stores/auth";

export function validateRequired(label: string) {
  return ({ value }: { value: string }) =>
    value.trim().length === 0 ? `${label} is required` : undefined;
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
      setError(null);
      try {
        const user = await login(transport, {
          username: value.username.trim(),
          password: value.password,
        });
        setUser(user);
        void navigate(next, { replace: true });
      } catch (e) {
        setError(errorMessage(e));
      }
    },
  });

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
            className="space-y-2"
            onSubmit={(e) => {
              e.preventDefault();
              e.stopPropagation();
              void form.validateAllFields("submit").then(() => form.handleSubmit());
            }}
          >
            {error && (
              <Alert variant="destructive" role="alert">
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
            <form.Field
              name="username"
              validators={{
                onBlur: validateRequired("Username"),
                onSubmit: validateRequired("Username"),
              }}
            >
              {(field) => (
                <TextField
                  id="username"
                  label="Username"
                  autoComplete="username"
                  autoFocus
                  value={field.state.value}
                  error={fieldError(field.state.meta.errors)}
                  onChange={field.handleChange}
                  onBlur={field.handleBlur}
                />
              )}
            </form.Field>
            <form.Field
              name="password"
              validators={{
                onBlur: validateRequired("Password"),
                onSubmit: validateRequired("Password"),
              }}
            >
              {(field) => (
                <TextField
                  id="password"
                  label="Password"
                  type="password"
                  autoComplete="current-password"
                  value={field.state.value}
                  error={fieldError(field.state.meta.errors)}
                  onChange={field.handleChange}
                  onBlur={field.handleBlur}
                />
              )}
            </form.Field>
            <form.Subscribe selector={(s) => s.isSubmitting}>
              {(submitting) => (
                <Button type="submit" className="mt-2 w-full" disabled={submitting}>
                  {submitting ? "Signing in..." : "Sign in"}
                </Button>
              )}
            </form.Subscribe>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
