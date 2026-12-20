// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

test("users page lists users and sessions", async ({ page }) => {
  await openSignedIn(page, "/users");
  await expect(page.getByRole("heading", { name: "Users", level: 1 })).toBeVisible();
  await expect(page.getByTestId("users-table")).toBeVisible();
  await expect(page.getByTestId("sessions-table")).toBeVisible();
});

test("create user dialog validates and creates", async ({ page }) => {
  test.skip(REAL, "would create a real user");
  const api = await openSignedIn(page, "/users");
  await page.getByRole("button", { name: "Create user" }).click();
  const dialog = page.getByRole("dialog", { name: "Create user" });
  await dialog.getByRole("button", { name: "Create user" }).click();
  await expect(dialog.getByText("Username is required")).toBeVisible();
  await expect(dialog.getByText("Password is required")).toBeVisible();

  await dialog.getByLabel("Username").fill("a b");
  await dialog.getByLabel("Password", { exact: true }).fill("short");
  await dialog.getByRole("button", { name: "Create user" }).click();
  await expect(dialog.getByText("Username cannot contain spaces")).toBeVisible();
  await expect(dialog.getByText("Password needs at least 8 bytes")).toBeVisible();

  await dialog.getByLabel("Username").fill("alice");
  await dialog.getByLabel("Password", { exact: true }).fill("a-long-password");
  await dialog.getByLabel("Confirm password").fill("something else");
  await dialog.getByRole("button", { name: "Create user" }).click();
  await expect(dialog.getByText("Passwords do not match")).toBeVisible();

  await dialog.getByLabel("Confirm password").fill("a-long-password");
  await dialog.getByLabel("Administrator").check();
  await dialog.getByRole("button", { name: "Create user" }).click();
  await expect(dialog).toBeHidden();
  const call = api!.calls.find((c) => c.method === "CreateUser");
  expect(call?.body).toMatchObject({
    username: "alice",
    password: "a-long-password",
    isAdmin: true,
  });
  await expect(page.getByTestId("users-table")).toContainText("alice");
});

test("delete a user with confirmation", async ({ page }) => {
  test.skip(REAL, "would delete a real user");
  await openSignedIn(page, "/users");
  await expect(page.getByRole("button", { name: "Delete user admin" })).toBeDisabled();
  await page.getByRole("button", { name: "Delete user viewer" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await expect(page.getByTestId("users-table")).not.toContainText("viewer");
});

test("revoke another session", async ({ page }) => {
  test.skip(REAL, "would revoke a real session");
  await openSignedIn(page, "/users");
  await expect(page.getByTestId("sessions-table")).toContainText("This session");
  await page.getByRole("button", { name: /Revoke session of admin from 192.0.2.77/ }).click();
  await expect(page.getByText("Session revoked.")).toBeVisible();
  await expect(page.getByTestId("sessions-table")).not.toContainText("192.0.2.77");
});

test("non-admins see only their own section", async ({ page }) => {
  test.skip(REAL, "uses mock users");
  await openSignedIn(page, "/users", { isAdmin: false });
  await expect(page.getByTestId("users-table")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Create user" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Change password" })).toBeVisible();
  await expect(page.getByTestId("sessions-table")).toBeVisible();
});

test("change own password dialog", async ({ page }) => {
  test.skip(REAL, "would change a real password");
  const api = await openSignedIn(page, "/users");
  await page.getByRole("button", { name: "Change password" }).click();
  const dialog = page.getByRole("dialog", { name: "Change password" });
  await dialog.getByLabel("Current password").fill("old-password");
  await dialog.getByLabel("New password", { exact: true }).fill("brand-new-password");
  await dialog.getByLabel("Confirm new password").fill("brand-new-password");
  await dialog.getByRole("button", { name: "Change password" }).click();
  await expect(page.getByText("Password changed.")).toBeVisible();
  const call = api!.calls.find((c) => c.method === "ChangePassword");
  expect(call?.body).toMatchObject({
    oldPassword: "old-password",
    newPassword: "brand-new-password",
  });
});

test("users page fits a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openSignedIn(page, "/users");
  await expect(page.getByTestId("sessions-table")).toBeVisible();
  await noHorizontalOverflow(page);
});
