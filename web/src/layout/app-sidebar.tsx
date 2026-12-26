// SPDX-License-Identifier: BSD-2-Clause
import {
  CalendarClock,
  HelpCircle,
  Network,
  Settings2,
  Users,
  Workflow,
  type LucideIcon,
} from "lucide-react";
import { NavLink, useLocation } from "react-router";
import { Brand } from "@/components/logo";
import {
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
  useSidebar,
} from "@/components/ui/sidebar";
import { useAuthStore } from "@/stores/auth";

interface NavItem {
  to: string;
  label: string;
  icon: LucideIcon;
  adminOnly?: boolean;
}

export const NAV: NavItem[] = [
  { to: "/units", label: "Units", icon: Network },
  { to: "/plans", label: "Plans", icon: Workflow },
  { to: "/events", label: "Events", icon: CalendarClock },
  { to: "/unhandled", label: "Unhandled keys", icon: HelpCircle },
  { to: "/config", label: "Configuration", icon: Settings2, adminOnly: true },
  { to: "/users", label: "Users", icon: Users },
];

export function AppSidebar() {
  const { pathname } = useLocation();
  const { isMobile, setOpenMobile } = useSidebar();
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);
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
              {NAV.filter((item) => admin || !item.adminOnly).map((item) => (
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
      <SidebarRail />
    </Sidebar>
  );
}
