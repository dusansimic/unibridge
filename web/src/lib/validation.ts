// SPDX-License-Identifier: BSD-2-Clause
export const MIN_PASSWORD = 8;
export const MAX_PASSWORD = 128;

export function validateUsername(value: string): string | undefined {
  const v = value.trim();
  if (v.length === 0) return "Username is required";
  if (v.length < 3) return "Username needs at least 3 characters";
  if (v.length > 64) return "Username can have at most 64 characters";
  if (!/^[A-Za-z0-9._-]+$/.test(v)) return "Use letters, digits, dot, dash or underscore";
  return undefined;
}

export function validateNewPassword(value: string): string | undefined {
  if (value.length === 0) return "Password is required";
  if (value.length < MIN_PASSWORD) return `Password needs at least ${MIN_PASSWORD} characters`;
  if (value.length > MAX_PASSWORD) return `Password can have at most ${MAX_PASSWORD} characters`;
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
