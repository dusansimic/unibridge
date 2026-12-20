// SPDX-License-Identifier: BSD-2-Clause
import { lazy, Suspense } from "react";
import { BrowserRouter, Navigate, Route, Routes } from "react-router";
import { PageSkeleton } from "@/components/table-skeleton";
import { AppShell } from "@/layout/app-shell";
import { RequireAuth } from "@/layout/require-auth";

// Each page is its own chunk, so /login does not download the rest of the app.
const lazyPage = <K extends string>(load: () => Promise<Record<K, React.ComponentType>>, name: K) =>
  lazy(() => load().then((m) => ({ default: m[name] })));

const LoginPage = lazyPage(() => import("@/pages/login-page"), "LoginPage");
const UnitsPage = lazyPage(() => import("@/pages/units-page"), "UnitsPage");
const UnitDetailPage = lazyPage(() => import("@/pages/unit-detail-page"), "UnitDetailPage");
const PlansPage = lazyPage(() => import("@/pages/plans-page"), "PlansPage");
const PlanDetailPage = lazyPage(() => import("@/pages/plan-detail-page"), "PlanDetailPage");
const EventsPage = lazyPage(() => import("@/pages/events-page"), "EventsPage");
const UnhandledPage = lazyPage(() => import("@/pages/unhandled-page"), "UnhandledPage");
const UsersPage = lazyPage(() => import("@/pages/users-page"), "UsersPage");
const NotFoundPage = lazyPage(() => import("@/pages/not-found-page"), "NotFoundPage");

function page(el: React.ReactNode) {
  return <Suspense fallback={<PageSkeleton />}>{el}</Suspense>;
}

export function AppRoutes() {
  return (
    <Routes>
      <Route
        path="/login"
        element={
          <Suspense fallback={<div className="min-h-svh bg-background" />}>
            <LoginPage />
          </Suspense>
        }
      />
      <Route element={<RequireAuth />}>
        <Route element={<AppShell />}>
          <Route path="/" element={<Navigate to="/units" replace />} />
          <Route path="/units" element={page(<UnitsPage />)} />
          <Route path="/units/:id" element={page(<UnitDetailPage />)} />
          <Route path="/plans" element={page(<PlansPage />)} />
          <Route path="/plans/:id" element={page(<PlanDetailPage />)} />
          <Route path="/events" element={page(<EventsPage />)} />
          <Route path="/unhandled" element={page(<UnhandledPage />)} />
          <Route path="/users" element={page(<UsersPage />)} />
          <Route path="*" element={page(<NotFoundPage />)} />
        </Route>
      </Route>
    </Routes>
  );
}

export function App() {
  return (
    <BrowserRouter>
      <AppRoutes />
    </BrowserRouter>
  );
}
