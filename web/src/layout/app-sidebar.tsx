// SPDX-License-Identifier: BSD-2-Clause
import { CalendarClock, HelpCircle, Network, ScrollText, Users, Workflow } from "lucide-react";
import { NavLink, useLocation } from "react-router";
import { Brand } from "@/components/logo";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
  useSidebar,
} from "@/components/ui/sidebar";

export const NAV = [
  { to: "/units", label: "Units", icon: Network },
  { to: "/plans", label: "Plans", icon: Workflow },
  { to: "/events", label: "Events", icon: CalendarClock },
  { to: "/unhandled", label: "Unhandled keys", icon: HelpCircle },
  { to: "/users", label: "Users", icon: Users },
] as const;

export function AppSidebar() {
  const { pathname } = useLocation();
  const { isMobile, setOpenMobile } = useSidebar();
  return (
    <Sidebar collapsible="icon">
      <SidebarHeader className="h-14 justify-center border-b px-3">
        <NavLink to="/units" aria-label="unibridge home">
          <Brand />
        </NavLink>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupContent>
            <SidebarMenu>
              {NAV.map((item) => (
                <SidebarMenuItem key={item.to}>
                  <SidebarMenuButton
                    asChild
                    tooltip={item.label}
                    isActive={pathname === item.to || pathname.startsWith(`${item.to}/`)}
                  >
                    <NavLink to={item.to} onClick={() => isMobile && setOpenMobile(false)}>
                      <item.icon />
                      <span>{item.label}</span>
                    </NavLink>
                  </SidebarMenuButton>
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      </SidebarContent>
      <SidebarFooter className="px-3 pb-3 text-xs text-sidebar-foreground/60 group-data-[collapsible=icon]:hidden">
        <span className="flex items-center gap-1.5">
          <ScrollText className="size-3.5" aria-hidden /> Demo data
        </span>
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  );
}
