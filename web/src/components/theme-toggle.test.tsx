// SPDX-License-Identifier: BSD-2-Clause
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";
import { ThemeProvider } from "@/components/theme-provider";
import { ThemeToggle } from "@/components/theme-toggle";

describe("ThemeToggle", () => {
  beforeEach(() => {
    localStorage.clear();
    document.documentElement.className = "";
  });

  it("switches to dark and persists the choice", async () => {
    render(
      <ThemeProvider>
        <ThemeToggle />
      </ThemeProvider>,
    );
    expect(document.documentElement).toHaveClass("light");
    await userEvent.click(screen.getByRole("button", { name: "Toggle theme" }));
    await userEvent.click(await screen.findByRole("menuitemradio", { name: /Dark/ }));
    expect(document.documentElement).toHaveClass("dark");
    expect(localStorage.getItem("unibridge-theme")).toBe("dark");
  });

  it("reads the stored theme and survives broken storage", async () => {
    localStorage.setItem("unibridge-theme", "dark");
    const { unmount } = render(
      <ThemeProvider>
        <ThemeToggle />
      </ThemeProvider>,
    );
    expect(document.documentElement).toHaveClass("dark");
    unmount();

    const orig = Storage.prototype.setItem;
    Storage.prototype.setItem = () => {
      throw new Error("blocked");
    };
    try {
      render(
        <ThemeProvider>
          <ThemeToggle />
        </ThemeProvider>,
      );
      await userEvent.click(screen.getByRole("button", { name: "Toggle theme" }));
      await userEvent.click(await screen.findByRole("menuitemradio", { name: /Light/ }));
      expect(document.documentElement).toHaveClass("light");
    } finally {
      Storage.prototype.setItem = orig;
    }
  });
});
