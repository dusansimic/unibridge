// SPDX-License-Identifier: BSD-2-Clause
// Rules of the port editor: the uplink, the protected ports and the optional port map.

/** The largest number that the API can carry (int32). */
export const MAX_INT = 2_147_483_647;

export interface PortsForm {
  /** UniFi port number of the uplink. */
  uplink: number;
  /** UniFi ports that unibridge never changes. The uplink is one of them. */
  protected: number[];
  /** False: a UniFi port and the device port have the same number. */
  mapOn: boolean;
  /** UniFi port -> device port, as typed. An empty text means no entry. */
  map: Record<number, string>;
}

export function defaultPortModel(): PortsForm {
  return { uplink: 1, protected: [1], mapOn: false, map: {} };
}

export function sortedPorts(ports: Iterable<number>): number[] {
  return [...new Set(ports)].sort((a, b) => a - b);
}

/**
 * Moves the uplink. The new uplink is protected, and the old one stays protected until the user
 * clears it: a port never loses its protection by itself.
 */
export function setUplink(p: PortsForm, uplink: number): PortsForm {
  return { ...p, uplink, protected: sortedPorts([...p.protected, p.uplink, uplink]) };
}

/** Protects or unprotects a port. The uplink is always protected. */
export function toggleProtected(p: PortsForm, port: number): PortsForm {
  if (port === p.uplink) return p;
  const on = !p.protected.includes(port);
  return {
    ...p,
    protected: on ? sortedPorts([...p.protected, port]) : p.protected.filter((n) => n !== port),
  };
}

/** Turns the port map on or off. A new map starts with the same numbers. */
export function setMapOn(p: PortsForm, on: boolean, portCount: number): PortsForm {
  if (!on || Object.keys(p.map).length > 0) return { ...p, mapOn: on };
  const map: Record<number, string> = {};
  for (let i = 1; i <= portCount; i++) map[i] = String(i);
  return { ...p, mapOn: true, map };
}

/** The port numbers of the editor: those of the model, then the used numbers that it lacks. */
export function editorPorts(p: PortsForm, portCount: number): number[] {
  const own = Array.from({ length: portCount }, (_, i) => i + 1);
  if (portCount === 0) return sortedPorts([p.uplink, ...p.protected]);
  return [...own, ...sortedPorts(p.protected.filter((n) => n > portCount))];
}

export function mapPorts(p: PortsForm, portCount: number): number[] {
  const own = Array.from({ length: portCount }, (_, i) => i + 1);
  const extra = Object.entries(p.map)
    .filter(([k, v]) => Number(k) > portCount && v.trim() !== "")
    .map(([k]) => Number(k));
  return [...own, ...sortedPorts(extra)];
}

/** The first problem of the port map and the UniFi port whose field has it, or undefined. */
export function portMapProblem(p: PortsForm): { port: number; message: string } | undefined {
  if (!p.mapOn) return undefined;
  const used = new Map<number, number>();
  for (const [k, v] of Object.entries(p.map)) {
    if (v.trim() === "") continue;
    const port = Number(k);
    const dev = Number(v);
    if (!Number.isInteger(dev) || dev < 1) {
      return { port, message: `Port ${k}: enter a device port number from 1` };
    }
    if (dev > MAX_INT) return { port, message: `Port ${k}: the number is too large` };
    const other = used.get(dev);
    if (other !== undefined) {
      return { port, message: `Ports ${other} and ${k} both use device port ${dev}` };
    }
    used.set(dev, port);
  }
  if ((p.map[p.uplink] ?? "").trim() === "") {
    return { port: p.uplink, message: `The uplink port ${p.uplink} needs a device port` };
  }
  return undefined;
}
