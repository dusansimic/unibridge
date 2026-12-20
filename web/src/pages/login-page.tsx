// SPDX-License-Identifier: BSD-2-Clause
import { useForm } from "@tanstack/react-form";
import { useState } from "react";
import { useNavigate } from "react-router";
import { Brand } from "@/components/logo";
import { ThemeToggle } from "@/components/theme-toggle";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { login } from "@/lib/auth";
import { useAuthStore } from "@/stores/auth";

export function validateRequired(label: string) {
  return ({ value }: { value: string }) =>
    value.trim().length === 0 ? `${label} is required` : undefined;
}

function fieldError(errors: unknown[]): string | undefined {
  const first = errors.find((e) => typeof e === "string");
  return typeof first === "string" ? first : undefined;
}

export function LoginPage() {
  const setUser = useAuthStore((s) => s.setUser);
  const navigate = useNavigate();
  const [error, setError] = useState<string | null>(null);

  const form = useForm({
    defaultValues: { username: "", password: "" },
    onSubmit: async ({ value }) => {
      setError(null);
      try {
        const user = await login({
          username: value.username.trim(),
          password: value.password,
        });
        setUser(user);
        void navigate("/units", { replace: true });
      } catch (e) {
        setError(e instanceof Error ? e.message : "Login failed");
      }
    },
  });

  return (
    <div className="flex min-h-svh flex-col items-center justify-center bg-background p-4">
      <div className="absolute top-3 right-3">
        <ThemeToggle />
      </div>
      <div className="mb-6">
        <Brand className="text-lg" />
      </div>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle>Sign in</CardTitle>
          <CardDescription>Use your unibridge admin account.</CardDescription>
        </CardHeader>
        <CardContent>
          <form
            noValidate
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              e.stopPropagation();
              void form.handleSubmit();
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
              {(field) => {
                const err = fieldError(field.state.meta.errors);
                return (
                  <div className="space-y-1.5">
                    <Label htmlFor="username">Username</Label>
                    <Input
                      id="username"
                      name="username"
                      autoComplete="username"
                      autoFocus
                      value={field.state.value}
                      aria-invalid={!!err}
                      aria-describedby={err ? "username-error" : undefined}
                      onBlur={field.handleBlur}
                      onChange={(e) => field.handleChange(e.target.value)}
                    />
                    {err && (
                      <p id="username-error" className="text-xs text-destructive">
                        {err}
                      </p>
                    )}
                  </div>
                );
              }}
            </form.Field>
            <form.Field
              name="password"
              validators={{
                onBlur: validateRequired("Password"),
                onSubmit: validateRequired("Password"),
              }}
            >
              {(field) => {
                const err = fieldError(field.state.meta.errors);
                return (
                  <div className="space-y-1.5">
                    <Label htmlFor="password">Password</Label>
                    <Input
                      id="password"
                      name="password"
                      type="password"
                      autoComplete="current-password"
                      value={field.state.value}
                      aria-invalid={!!err}
                      aria-describedby={err ? "password-error" : undefined}
                      onBlur={field.handleBlur}
                      onChange={(e) => field.handleChange(e.target.value)}
                    />
                    {err && (
                      <p id="password-error" className="text-xs text-destructive">
                        {err}
                      </p>
                    )}
                  </div>
                );
              }}
            </form.Field>
            <form.Subscribe selector={(s) => s.isSubmitting}>
              {(submitting) => (
                <Button type="submit" className="w-full" disabled={submitting}>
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
