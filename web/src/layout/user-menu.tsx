// SPDX-License-Identifier: BSD-2-Clause
import { useTransport } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { LogOut } from "lucide-react";
import { useState } from "react";
import { LeaveDialog } from "@/components/leave-dialog";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { logout } from "@/lib/auth";
import { useAuthStore } from "@/stores/auth";
import { useUnsavedStore } from "@/stores/unsaved";

export function UserMenu() {
  const user = useAuthStore((s) => s.user);
  const setUser = useAuthStore((s) => s.setUser);
  const transport = useTransport();
  const queryClient = useQueryClient();
  const name = user?.username ?? "guest";
  const unsaved = useUnsavedStore((s) => s.unsaved);
  const [asking, setAsking] = useState(false);
  // The save ended while the dialog was open: there is nothing to ask any more.
  if (asking && unsaved === null) setAsking(false);

  async function onLogout() {
    setAsking(false);
    await logout(transport);
    queryClient.clear();
    // The route guard sends anonymous visitors to /login.
    setUser(null);
  }

  return (
    <div className="flex items-center gap-1.5">
      {user?.isAdmin && (
        <Badge variant="secondary" className="hidden sm:inline-flex" data-testid="admin-badge">
          Admin
        </Badge>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            className="gap-2 rounded-full px-1.5"
            aria-label={`User menu for ${name}`}
          >
            <Avatar className="size-6">
              <AvatarFallback className="bg-primary text-[10px] font-semibold text-primary-foreground">
                {name.slice(0, 2).toUpperCase()}
              </AvatarFallback>
            </Avatar>
            <span className="hidden max-w-32 truncate text-sm sm:inline" data-testid="username">
              {name}
            </span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-44">
          <DropdownMenuLabel className="flex flex-col">
            <span className="text-sm font-medium">{name}</span>
            <span className="text-xs font-normal text-muted-foreground">
              {user?.isAdmin ? "Administrator" : "User"}
            </span>
          </DropdownMenuLabel>
          <DropdownMenuSeparator />
          <DropdownMenuItem onSelect={() => (unsaved ? setAsking(true) : void onLogout())}>
            <LogOut className="size-4" /> Log out
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <LeaveDialog
        open={asking}
        saving={unsaved === "saving"}
        action="Log out"
        onStay={() => setAsking(false)}
        onLeave={() => void onLogout()}
      />
    </div>
  );
}
