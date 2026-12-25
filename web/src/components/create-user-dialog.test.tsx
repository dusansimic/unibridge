// SPDX-License-Identifier: BSD-2-Clause
import { createRouterTransport } from "@connectrpc/connect";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { CreateUserDialog } from "@/components/create-user-dialog";
import { UserService } from "@/gen/unibridge/admin/v1/admin_pb";
import { validateConfirm, validateNewPassword, validateUsername } from "@/lib/validation";
import { renderWithApp } from "@/test/render";

describe("validators", () => {
  it("checks usernames", () => {
    expect(validateUsername("")).toMatch(/required/);
    expect(validateUsername("a")).toBeUndefined();
    expect(validateUsername("bad name")).toMatch(/spaces/);
    expect(validateUsername(" lead")).toMatch(/spaces/);
    expect(validateUsername("a".repeat(64))).toBeUndefined();
    expect(validateUsername("a".repeat(65))).toMatch(/at most 64/);
    expect(validateUsername("š".repeat(33))).toMatch(/at most 64 bytes/);
    expect(validateUsername("ok.name-1")).toBeUndefined();
  });
  it("checks passwords", () => {
    expect(validateNewPassword("short")).toMatch(/at least 8 bytes/);
    expect(validateNewPassword("1234567")).toMatch(/at least 8/);
    expect(validateNewPassword("ččččč")).toBeUndefined(); // 10 bytes
    expect(validateNewPassword("x".repeat(256))).toBeUndefined();
    expect(validateNewPassword("x".repeat(257))).toMatch(/at most 256 bytes/);
    expect(validateNewPassword("long enough pw")).toBeUndefined();
    expect(validateConfirm("x", "y")).toMatch(/do not match/);
    expect(validateConfirm("y", "y")).toBeUndefined();
  });
});

function setup() {
  const createUser = vi.fn((req: { username: string }) => ({
    user: { id: 5n, username: req.username },
  }));
  const transport = createRouterTransport(({ service }) => {
    service(UserService, { createUser });
  });
  const onOpenChange = vi.fn();
  renderWithApp(<CreateUserDialog open onOpenChange={onOpenChange} />, { transport });
  return { createUser, onOpenChange };
}

describe("CreateUserDialog", () => {
  it("shows validation errors and does not call the API", async () => {
    const { createUser } = setup();
    await userEvent.click(screen.getByRole("button", { name: "Create user" }));
    expect(await screen.findByText("Username is required")).toBeInTheDocument();
    expect(await screen.findByText("Password is required")).toBeInTheDocument();
    expect(await screen.findByText("Confirm the password")).toBeInTheDocument();
    expect(createUser).not.toHaveBeenCalled();
  });

  it("flags a password mismatch", async () => {
    const { createUser } = setup();
    await userEvent.type(screen.getByLabelText("Username"), "alice");
    await userEvent.type(screen.getByLabelText("Password"), "correct horse");
    await userEvent.type(screen.getByLabelText("Confirm password"), "different");
    await userEvent.click(screen.getByRole("button", { name: "Create user" }));
    expect(await screen.findByText("Passwords do not match")).toBeInTheDocument();
    expect(createUser).not.toHaveBeenCalled();
  });

  it("submits valid input including the admin flag", async () => {
    const { createUser, onOpenChange } = setup();
    await userEvent.type(screen.getByLabelText("Username"), "alice");
    await userEvent.type(screen.getByLabelText("Password"), "correct horse");
    await userEvent.type(screen.getByLabelText("Confirm password"), "correct horse");
    await userEvent.click(screen.getByLabelText("Administrator"));
    await userEvent.click(screen.getByRole("button", { name: "Create user" }));
    await waitFor(() => expect(createUser).toHaveBeenCalledTimes(1));
    expect((createUser.mock.calls[0] as unknown[])[0]).toMatchObject({
      username: "alice",
      password: "correct horse",
      isAdmin: true,
    });
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });
});
