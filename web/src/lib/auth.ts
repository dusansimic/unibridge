// SPDX-License-Identifier: BSD-2-Clause
import type { AuthUser } from "@/stores/auth";

export interface Credentials {
  username: string;
  password: string;
}

/**
 * PLACEHOLDER. The next step replaces this with a call to AuthService.Login
 * through the ConnectRPC transport. For now it accepts any credentials.
 */
export async function login(credentials: Credentials): Promise<AuthUser> {
  await new Promise((resolve) => setTimeout(resolve, 150));
  return { id: "1", username: credentials.username, isAdmin: true };
}

/** PLACEHOLDER for AuthService.Logout. */
export async function logout(): Promise<void> {
  await Promise.resolve();
}
