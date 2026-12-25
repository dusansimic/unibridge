// SPDX-License-Identifier: BSD-2-Clause
// Rules match the backend (internal/admin/auth/limits.go): username 1-64 bytes without spaces, tabs or
// line breaks, password 8-256 bytes. The backend counts UTF-8 bytes, not characters.
export const MIN_PASSWORD_BYTES = 8;
export const MAX_PASSWORD_BYTES = 256;
export const MAX_USERNAME_BYTES = 64;

const utf8 = new TextEncoder();
const byteLength = (value: string) => utf8.encode(value).length;

/** Removes the same characters as strings.TrimSpace in Go. String.trim() has a different set. */
export function trimUsername(value: string): string {
  return value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");
}

export function validateUsername(value: string): string | undefined {
  if (value.length === 0) return "Username is required";
  if (/[ \t\r\n]/.test(value)) return "Username cannot contain spaces";
  if (byteLength(value) > MAX_USERNAME_BYTES) {
    return `Username can have at most ${MAX_USERNAME_BYTES} bytes`;
  }
  return undefined;
}

export function validateNewPassword(value: string): string | undefined {
  if (value.length === 0) return "Password is required";
  const bytes = byteLength(value);
  if (bytes < MIN_PASSWORD_BYTES) return `Password needs at least ${MIN_PASSWORD_BYTES} bytes`;
  if (bytes > MAX_PASSWORD_BYTES) return `Password can have at most ${MAX_PASSWORD_BYTES} bytes`;
  return undefined;
}

/** Login has no minimum length, so an old short password still works. */
export function validateLoginPassword(value: string): string | undefined {
  if (value.length === 0) return "Password is required";
  if (byteLength(value) > MAX_PASSWORD_BYTES) {
    return `Password can have at most ${MAX_PASSWORD_BYTES} bytes`;
  }
  return undefined;
}

export function validateConfirm(value: string, password: string): string | undefined {
  if (value.length === 0) return "Confirm the password";
  if (value !== password) return "Passwords do not match";
  return undefined;
}

export function fieldError(errors: unknown[]): string | undefined {
  const first = errors.find((e) => typeof e === "string");
  return typeof first === "string" ? first : undefined;
}
