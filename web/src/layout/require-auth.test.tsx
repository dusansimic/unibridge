// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { beforeEach, describe, expect, it } from "vitest";
import { AuthService } from "@/gen/unibridge/admin/v1/admin_pb";
import { RequireAuth } from "@/layout/require-auth";
import { safeNextPath } from "@/lib/auth";
import { useAuthStore } from "@/stores/auth";

function Where() {
  const l = useLocation();
  return <p data-testid="where">{l.pathname + l.search}</p>;
}

function setup(
  me: () => { user?: { id: bigint; username: string; isAdmin: boolean } },
  route: string,
) {
  const transport = createRouterTransport(({ service }) => {
    service(AuthService, { me });
  });
  return render(
    <TransportProvider transport={transport}>
      <MemoryRouter initialEntries={[route]}>
        <Routes>
          <Route path="/login" element={<Where />} />
          <Route element={<RequireAuth />}>
            <Route path="/plans/:id" element={<p>secret plan</p>} />
          </Route>
        </Routes>
      </MemoryRouter>
    </TransportProvider>,
  );
}

describe("RequireAuth", () => {
  beforeEach(() => useAuthStore.getState().reset());

  it("redirects to /login and keeps the intended path", async () => {
    setup(() => {
      throw new ConnectError("no session", Code.Unauthenticated);
    }, "/plans/41?x=1");
    await waitFor(() =>
      expect(screen.getByTestId("where")).toHaveTextContent(
        `/login?next=${encodeURIComponent("/plans/41?x=1")}`,
      ),
    );
    expect(screen.queryByText("secret plan")).not.toBeInTheDocument();
  });

  it("renders the page when Me succeeds", async () => {
    setup(() => ({ user: { id: 1n, username: "admin", isAdmin: true } }), "/plans/41");
    expect(await screen.findByText("secret plan")).toBeInTheDocument();
    expect(useAuthStore.getState().user?.username).toBe("admin");
  });

  it("shows a retryable error when the server is unreachable", async () => {
    setup(() => {
      throw new ConnectError("down", Code.Unavailable);
    }, "/plans/41");
    expect(await screen.findByTestId("error-alert")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /retry/i })).toBeInTheDocument();
  });

  it("redirects when the session expires later", async () => {
    setup(() => ({ user: { id: 1n, username: "admin", isAdmin: false } }), "/plans/9");
    await screen.findByText("secret plan");
    useAuthStore.getState().setUser(null);
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/login?next="));
  });
});

describe("safeNextPath", () => {
  it("accepts only local absolute paths", () => {
    expect(safeNextPath("/plans/4")).toBe("/plans/4");
    expect(safeNextPath("//evil.example")).toBe("/units");
    expect(safeNextPath("https://evil.example")).toBe("/units");
    expect(safeNextPath("/login")).toBe("/units");
    expect(safeNextPath(null)).toBe("/units");
  });
});
