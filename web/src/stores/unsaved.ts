// SPDX-License-Identifier: BSD-2-Clause
// Tells the parts outside a form (log out, an expired session) that the form has edits.
import { create } from "zustand";

/** "edits": not sent yet. "saving": the request runs. */
export type Unsaved = "edits" | "saving" | null;

export const useUnsavedStore = create<{ unsaved: Unsaved; setUnsaved: (u: Unsaved) => void }>(
  (set) => ({ unsaved: null, setUnsaved: (unsaved) => set({ unsaved }) }),
);
