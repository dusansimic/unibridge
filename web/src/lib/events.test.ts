// SPDX-License-Identifier: BSD-2-Clause
import { describe, expect, it } from "vitest";
import { eventTone, KNOWN_KINDS } from "@/lib/events";

describe("eventTone", () => {
  it("colors known kinds", () => {
    expect(eventTone("plan.applied")).toBe("success");
    expect(eventTone("plan.failed")).toBe("danger");
    expect(eventTone("error")).toBe("danger");
    expect(eventTone("plan.held")).toBe("warning");
    expect(eventTone("inform.state")).toBe("primary");
  });
  it("mutes unknown kinds, including object property names", () => {
    expect(eventTone("brand.new")).toBe("muted");
    expect(eventTone("constructor")).toBe("muted");
  });
  it("has a tone for every known kind", () => {
    for (const k of KNOWN_KINDS) expect(eventTone(k)).toBeDefined();
  });
});
