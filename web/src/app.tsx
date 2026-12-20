// SPDX-License-Identifier: BSD-2-Clause
import { BrowserRouter, Navigate, Route, Routes } from "react-router";
import { AppShell } from "@/layout/app-shell";
import { RequireAuth } from "@/layout/require-auth";
import { EventsPage } from "@/pages/events-page";
import { LoginPage } from "@/pages/login-page";
import { NotFoundPage } from "@/pages/not-found-page";
import { PlanDetailPage } from "@/pages/plan-detail-page";
import { PlansPage } from "@/pages/plans-page";
import { UnhandledPage } from "@/pages/unhandled-page";
import { UnitDetailPage } from "@/pages/unit-detail-page";
import { UnitsPage } from "@/pages/units-page";
import { UsersPage } from "@/pages/users-page";

export function AppRoutes() {
  return (
    <Routes>
      <Route path="/login" element={<LoginPage />} />
      <Route element={<RequireAuth />}>
        <Route element={<AppShell />}>
          <Route path="/" element={<Navigate to="/units" replace />} />
          <Route path="/units" element={<UnitsPage />} />
          <Route path="/units/:id" element={<UnitDetailPage />} />
          <Route path="/plans" element={<PlansPage />} />
          <Route path="/plans/:id" element={<PlanDetailPage />} />
          <Route path="/events" element={<EventsPage />} />
          <Route path="/unhandled" element={<UnhandledPage />} />
          <Route path="/users" element={<UsersPage />} />
          <Route path="*" element={<NotFoundPage />} />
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
