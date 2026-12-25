// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@/components/theme-provider";
import { AuthService } from "@/gen/unibridge/admin/v1/admin_pb";
import { loginErrorMessage } from "@/lib/errors";
import { trimUsername, validateLoginPassword, validateUsername } from "@/lib/validation";
import { LoginPage } from "@/pages/login-page";
import { useAuthStore } from "@/stores/auth";
import { renderWithApp } from "@/test/render";

// internal/admin/auth/limits_test.go has the same cases for the backend.
describe("login validators", () => {
  const username = (value: string) => validateUsername(trimUsername(value));

  it("counts username bytes, not characters", () => {
    for (const ok of ["a", "a".repeat(64), "š".repeat(32), "😀".repeat(16)]) {
      expect(username(ok)).toBeUndefined();
    }
    for (const long of ["a".repeat(65), "š".repeat(32) + "a", "😀".repeat(16) + "a"]) {
      expect(username(long)).toBe("Username can have at most 64 bytes");
    }
  });

  it("trims the username like the backend and rejects spaces inside", () => {
    expect(trimUsername(" \u00a0admin\t\u0085\n")).toBe("admin");
    expect(username(` ${"a".repeat(64)} `)).toBeUndefined();
    expect(username(" \t")).toBe("Username is required");
    for (const bad of ["two words", "tab\tname", "line\nbreak"]) {
      expect(username(bad)).toBe("Username cannot contain spaces");
    }
    expect(username("non\u00a0breaking")).toBeUndefined();
  });

  it("allows short passwords and passwords of spaces, up to 256 bytes", () => {
    expect(validateLoginPassword("")).toBe("Password is required");
    for (const ok of ["x", "   ", "x".repeat(256), "😀".repeat(64)]) {
      expect(validateLoginPassword(ok)).toBeUndefined();
    }
    for (const long of ["x".repeat(257), "😀".repeat(64) + "x"]) {
      expect(validateLoginPassword(long)).toBe("Password can have at most 256 bytes");
    }
  });
});

describe("loginErrorMessage", () => {
  const throttled = (retryAfter?: string) =>
    loginErrorMessage(
      new ConnectError(
        "too many failed logins, try again later",
        Code.ResourceExhausted,
        retryAfter === undefined ? undefined : { "Retry-After": retryAfter },
      ),
    );

  it("shows the wait time in minutes, rounded up", () => {
    expect(throttled("900")).toBe("Too many failed sign-in attempts. Try again in 15 minutes.");
    expect(throttled("61")).toMatch(/in 2 minutes\.$/);
    expect(throttled("1")).toMatch(/in 1 minute\.$/);
  });

  it("works without a usable wait time", () => {
    for (const value of [undefined, "", "soon", "-5", "Wed, 21 Oct 2026 07:28:00 GMT"]) {
      expect(throttled(value)).toBe("Too many failed sign-in attempts. Try again later.");
    }
  });

  it("tells an unreachable server from a server error", () => {
    expect(loginErrorMessage(new ConnectError("Failed to fetch", Code.Unavailable))).toBe(
      "Cannot reach the server. Check your connection and try again.",
    );
    expect(loginErrorMessage(new ConnectError("internal error", Code.Internal))).toBe(
      "The server could not sign you in (internal error). Try again.",
    );
  });

  it("keeps errors of the UI itself", () => {
    expect(loginErrorMessage(new Error("Check cookie settings."))).toBe("Check cookie settings.");
  });
});

function setup(login: (req: { username: string; password: string }) => object = () => ({})) {
  const spy = vi.fn(login);
  const transport = createRouterTransport(({ service }) => {
    service(AuthService, {
      login: spy,
      me: () => ({ user: { id: 1n, username: "admin", isAdmin: true } }),
    });
  });
  renderWithApp(
    <ThemeProvider>
      <LoginPage />
    </ThemeProvider>,
    { transport, route: "/login" },
  );
  return {
    login: spy,
    username: screen.getByLabelText<HTMLInputElement>("Username"),
    password: screen.getByLabelText<HTMLInputElement>("Password"),
    button: screen.getByRole("button", { name: "Sign in" }),
  };
}

describe("LoginPage", () => {
  beforeEach(() => useAuthStore.getState().reset());

  it("marks the button as disabled until the form is valid", async () => {
    const { username, password, button } = setup();
    expect(button).toHaveAttribute("aria-disabled", "true");
    await userEvent.type(username, "admin");
    expect(button).toHaveAttribute("aria-disabled", "true");
    await userEvent.type(password, "x");
    expect(button).toHaveAttribute("aria-disabled", "false");
    await userEvent.type(username, " two");
    expect(button).toHaveAttribute("aria-disabled", "true");
  });

  it("moves the focus to the first field with an error and describes it", async () => {
    const { login, username, password, button } = setup();
    await userEvent.type(password, "{Enter}");
    await waitFor(() => expect(username).toHaveFocus());
    expect(username).toHaveAccessibleDescription("Username is required");
    expect(username).toBeInvalid();
    expect(password).toHaveAccessibleDescription("Password is required");

    await userEvent.type(username, "admin");
    await userEvent.click(button);
    await waitFor(() => expect(password).toHaveFocus());
    expect(username).toHaveAccessibleDescription("");
    expect(login).not.toHaveBeenCalled();
  });

  it("sends a trimmed username and an unchanged password, once", async () => {
    let finish = () => {};
    const { login, username, password, button } = setup(
      () => new Promise<object>((resolve) => (finish = () => resolve({}))),
    );
    await userEvent.type(username, "  admin ");
    await userEvent.type(password, " p w ");
    await userEvent.click(button);
    await waitFor(() => expect(login).toHaveBeenCalledTimes(1));
    expect(button).toHaveTextContent("Signing in...");
    expect(button).toHaveAttribute("aria-disabled", "true");
    await userEvent.click(button);
    await userEvent.type(password, "{Enter}");
    finish();
    await waitFor(() => expect(useAuthStore.getState().user?.username).toBe("admin"));
    expect(login).toHaveBeenCalledTimes(1);
    expect(login.mock.calls[0]![0]).toMatchObject({ username: "admin", password: " p w " });
  });

  it("signs in with values that were filled without events", async () => {
    const { login, username, password, button } = setup();
    username.value = "admin";
    password.value = "secret";
    fireEvent.blur(username);
    expect(username).toHaveValue("admin");
    await userEvent.click(button);
    await waitFor(() => expect(login).toHaveBeenCalledTimes(1));
    expect(login.mock.calls[0]![0]).toMatchObject({ username: "admin", password: "secret" });
  });

  it("signs in with Enter right after a fill without events", async () => {
    const { login, username, password } = setup();
    expect(username).toHaveFocus();
    username.value = "admin";
    password.value = "secret";
    await userEvent.keyboard("{Enter}"); // no blur before the submit
    await waitFor(() => expect(login).toHaveBeenCalledTimes(1));
    expect(login.mock.calls[0]![0]).toMatchObject({ username: "admin", password: "secret" });
  });

  it.each([
    [Code.Unauthenticated, "Wrong username or password."],
    [Code.ResourceExhausted, "Too many failed sign-in attempts. Try again later."],
    [Code.Unavailable, "Cannot reach the server. Check your connection and try again."],
    [Code.DeadlineExceeded, "Cannot reach the server. Check your connection and try again."],
    [Code.Internal, "The server could not sign you in (raw text). Try again."],
  ])("shows the server error %s and lets the user try again", async (code, message) => {
    let fail = true;
    const { username, password, button } = setup(() => {
      if (fail) throw new ConnectError("raw text", code);
      return {};
    });
    await userEvent.type(username, "admin");
    await userEvent.type(password, "secret");
    await userEvent.click(button);
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(button).toHaveAttribute("aria-disabled", "false");
    fail = false;
    await userEvent.click(button);
    await waitFor(() => expect(useAuthStore.getState().user?.username).toBe("admin"));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
