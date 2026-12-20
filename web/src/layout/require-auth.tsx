// SPDX-License-Identifier: BSD-2-Clause
import { useTransport } from "@connectrpc/connect-query";
import { useEffect, useState } from "react";
import { Navigate, Outlet, useLocation } from "react-router";
import { ErrorAlert } from "@/components/error-alert";
import { Skeleton } from "@/components/ui/skeleton";
import { fetchMe } from "@/lib/auth";
import { useAuthStore } from "@/stores/auth";

/**
 * Route guard. Checks the session with AuthService.Me once, then trusts the auth store.
 * Anonymous visitors go to /login and come back to the page they asked for.
 */
export function RequireAuth() {
  const status = useAuthStore((s) => s.status);
  const setUser = useAuthStore((s) => s.setUser);
  const transport = useTransport();
  const location = useLocation();
  const [error, setError] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (status !== "unknown") return;
    let cancelled = false;
    fetchMe(transport).then(
      (user) => {
        if (!cancelled) setUser(user);
      },
      (e: unknown) => {
        if (!cancelled) setError(e);
      },
    );
    return () => {
      cancelled = true;
    };
  }, [status, transport, setUser, attempt]);

  if (status === "authenticated") return <Outlet />;
  if (status === "anonymous") {
    const next = location.pathname + location.search;
    const target =
      next === "/" || next === "/units" ? "/login" : `/login?next=${encodeURIComponent(next)}`;
    return <Navigate to={target} replace />;
  }
  if (error) {
    return (
      <div className="mx-auto max-w-md p-6">
        <ErrorAlert
          error={error}
          title="Could not check your session"
          onRetry={() => {
            setError(null);
            setAttempt((n) => n + 1);
          }}
        />
      </div>
    );
  }
  return (
    <div className="p-6" data-testid="auth-loading" aria-busy="true">
      <Skeleton className="h-8 w-48" />
    </div>
  );
}
