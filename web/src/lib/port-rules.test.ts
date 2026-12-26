// SPDX-License-Identifier: BSD-2-Clause
import { describe, expect, it } from "vitest";
import {
  defaultPortModel,
  editorPorts,
  portMapProblem,
  setMapOn,
  setUplink,
  toggleProtected,
} from "./port-rules";

describe("port rules", () => {
  it("keeps the old uplink protected when the uplink moves", () => {
    const moved = setUplink(defaultPortModel(), 3);
    expect(moved.uplink).toBe(3);
    expect(moved.protected).toEqual([1, 3]);
    // Now the old one can be cleared.
    expect(toggleProtected(moved, 1).protected).toEqual([3]);
  });

  it("never removes the protection of the uplink", () => {
    const p = defaultPortModel();
    expect(toggleProtected(p, 1)).toBe(p);
  });

  it("protects and unprotects a port", () => {
    const on = toggleProtected(defaultPortModel(), 5);
    expect(on.protected).toEqual([1, 5]);
    expect(toggleProtected(on, 5).protected).toEqual([1]);
  });

  it("shows protected ports that the model does not have", () => {
    const p = toggleProtected(defaultPortModel(), 12);
    expect(editorPorts(p, 5)).toEqual([1, 2, 3, 4, 5, 12]);
  });

  it("starts a map with the same numbers and finds its errors", () => {
    const p = setMapOn(defaultPortModel(), true, 3);
    expect(p.map).toEqual({ 1: "1", 2: "2", 3: "3" });
    expect(portMapProblem(p)).toBeUndefined();
    expect(portMapProblem({ ...p, map: { ...p.map, 2: "3" } })).toEqual({
      port: 3,
      message: "Ports 2 and 3 both use device port 3",
    });
    expect(portMapProblem({ ...p, map: { ...p.map, 1: "" } })?.port).toBe(1);
    expect(portMapProblem({ ...p, map: { ...p.map, 2: "x" } })?.port).toBe(2);
    expect(portMapProblem({ ...p, mapOn: false, map: { 1: "x" } })).toBeUndefined();
  });
});
