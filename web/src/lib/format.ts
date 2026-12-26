// SPDX-License-Identifier: BSD-2-Clause
// Text forms of numbers for tables and cards.

export const DASH = "\u2014";

export function fmtCount(n: number): string {
  return n.toLocaleString("en-US");
}

export function fmtBytes(n: number): string {
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(1)} ${units[i]}`;
}

/** A link rate; 0 means not known. */
export function fmtRate(kbps: number): string {
  if (kbps <= 0) return DASH;
  return kbps >= 1_000_000
    ? `${Number((kbps / 1_000_000).toFixed(1))} Gbps`
    : `${Number((kbps / 1000).toFixed(1))} Mbps`;
}

/** How long a client is connected, in its two largest units; 0 means not known. */
export function fmtDuration(seconds: number): string {
  if (seconds <= 0) return DASH;
  if (seconds < 60) return "< 1 min";
  const d = Math.floor(seconds / 86_400);
  const h = Math.floor((seconds % 86_400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d} d ${h} h`;
  if (h > 0) return `${h} h ${m} min`;
  return `${m} min`;
}

/** A word for the signal of a client, so that the quality does not depend on colour. */
export function signalQuality(dbm: number): "Excellent" | "Good" | "Fair" | "Weak" {
  if (dbm >= -55) return "Excellent";
  if (dbm >= -67) return "Good";
  if (dbm >= -75) return "Fair";
  return "Weak";
}

export function bandName(band: string, radio: number): string {
  return band || `Radio ${radio}`;
}
