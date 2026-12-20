// SPDX-License-Identifier: BSD-2-Clause
// Rules match the backend: username 1-64 characters without whitespace, password 8-256 bytes.
export const MIN_PASSWORD_BYTES = 8;
export const MAX_PASSWORD_BYTES = 256;
export const MAX_USERNAME = 64;

const utf8 = new TextEncoder();

export function validateUsername(value: string): string | undefined {
  if (value.length === 0) return "Username is required";
  if (/\s/.test(value)) return "Username cannot contain spaces";
  if ([...value].length > MAX_USERNAME) {
    return `Username can have at most ${MAX_USERNAME} characters`;
  }
  return undefined;
}

export function validateNewPassword(value: string): string | undefined {
  if (value.length === 0) return "Password is required";
  const bytes = utf8.encode(value).length;
  if (bytes < MIN_PASSWORD_BYTES) return `Password needs at least ${MIN_PASSWORD_BYTES} bytes`;
  if (bytes > MAX_PASSWORD_BYTES) return `Password can have at most ${MAX_PASSWORD_BYTES} bytes`;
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
