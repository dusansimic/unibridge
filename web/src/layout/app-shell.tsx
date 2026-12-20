// SPDX-License-Identifier: BSD-2-Clause
import { Outlet, useLocation } from "react-router";
import { ThemeToggle } from "@/components/theme-toggle";
import { Separator } from "@/components/ui/separator";
import { SidebarInset, SidebarProvider, SidebarTrigger } from "@/components/ui/sidebar";
import { AppSidebar, NAV } from "@/layout/app-sidebar";
import { UserMenu } from "@/layout/user-menu";

function titleFor(pathname: string): string {
  const item = NAV.find((n) => pathname === n.to || pathname.startsWith(`${n.to}/`));
  return item?.label ?? "unibridge";
}

export function AppShell() {
  const { pathname } = useLocation();
  return (
    <SidebarProvider>
      <AppSidebar />
      <SidebarInset className="min-w-0">
        <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center gap-2 border-b bg-background/90 px-3 backdrop-blur sm:px-4">
          <SidebarTrigger aria-label="Toggle navigation" />
          <Separator orientation="vertical" className="mx-1 h-5" />
          <span className="truncate text-sm font-medium" data-testid="top-title">
            {titleFor(pathname)}
          </span>
          <div className="ml-auto flex items-center gap-1">
            <ThemeToggle />
            <UserMenu />
          </div>
        </header>
        <main className="mx-auto w-full max-w-7xl flex-1 p-3 sm:p-5">
          <Outlet />
        </main>
      </SidebarInset>
    </SidebarProvider>
  );
}
