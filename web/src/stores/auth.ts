// SPDX-License-Identifier: BSD-2-Clause
import { create } from "zustand";

export interface AuthUser {
  id: string;
  username: string;
  isAdmin: boolean;
}

export type AuthStatus = "unknown" | "authenticated" | "anonymous";

interface AuthState {
  user: AuthUser | null;
  status: AuthStatus;
  setUser: (user: AuthUser | null) => void;
  reset: () => void;
}

export const useAuthStore = create<AuthState>((set) => ({
  user: null,
  status: "unknown",
  setUser: (user) => set({ user, status: user ? "authenticated" : "anonymous" }),
  reset: () => set({ user: null, status: "unknown" }),
}));
