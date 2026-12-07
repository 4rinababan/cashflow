import { NavLink, Navigate, Outlet, useLocation } from "react-router";
import { ErrorBox, Icon, Loading, Logo, type IconName } from "../../components/ui";
import { useSession } from "../../session/session";
import { WorkspaceProvider, useWorkspace } from "../../session/workspace";
import { BroadcastPopup, NotificationBell } from "./broadcasts";
import { WorkspaceChip } from "./WorkspaceChip";

interface NavItem {
  to: string;
  label: string;
  icon: IconName;
  end?: boolean;
}

// Desktop sidebar.
const sidebar: NavItem[] = [
  { to: "/app", label: "Beranda", icon: "home", end: true },
  { to: "/app/transaksi", label: "Transaksi", icon: "receipt" },
  { to: "/app/scan", label: "Scan struk", icon: "scan" },
  { to: "/app/laporan", label: "Laporan", icon: "chart" },
  { to: "/app/akun", label: "Akun & dompet", icon: "wallet" },
  { to: "/app/profil", label: "Profil", icon: "person" },
];

const secondary: NavItem[] = [
  { to: "/app/kategori", label: "Kategori", icon: "category" },
  { to: "/app/workspace", label: "Workspace & anggota", icon: "workspaces" },
];

// Phone bottom bar, as in the Android app: the scan button sits raised in
// the middle, and "Akun" is the profile menu (wallets, categories and
// workspaces are opened from there).
const tabsLeft: NavItem[] = [
  { to: "/app", label: "Beranda", icon: "home", end: true },
  { to: "/app/transaksi", label: "Transaksi", icon: "receipt" },
];
const tabsRight: NavItem[] = [
  { to: "/app/laporan", label: "Laporan", icon: "chart" },
  { to: "/app/profil", label: "Akun", icon: "person" },
];
const profileSection = ["/app/profil", "/app/akun", "/app/kategori", "/app/workspace"];

function sidebarLinkClass({ isActive }: { isActive: boolean }) {
  return `flex items-center gap-3 rounded-xl px-3 py-2 text-sm font-medium transition ${
    isActive ? "bg-brand/10 text-brand" : "text-slate-600 hover:bg-slate-100"
  }`;
}

function Tab({ item, forceActive }: { item: NavItem; forceActive?: boolean }) {
  return (
    <NavLink
      to={item.to}
      end={item.end}
      className={({ isActive }) =>
        `flex flex-col items-center gap-0.5 py-2 text-[11px] font-medium ${isActive || forceActive ? "text-brand" : "text-slate-400"}`
      }
    >
      <Icon name={item.icon} />
      {item.label}
    </NavLink>
  );
}

function BottomNav() {
  const { pathname } = useLocation();
  const inProfile = profileSection.some((p) => pathname.startsWith(p));
  return (
    <nav
      aria-label="Menu utama"
      className="fixed inset-x-0 bottom-0 z-20 rounded-t-[22px] bg-white pb-[env(safe-area-inset-bottom)] shadow-[0_-4px_18px_rgba(26,76,122,0.10)] md:hidden"
    >
      <div className="grid h-16 grid-cols-5 items-center">
        {tabsLeft.map((item) => (
          <Tab key={item.to} item={item} />
        ))}
        <NavLink
          to="/app/scan"
          aria-label="Scan struk"
          className="mx-auto -mt-9 flex h-[62px] w-[62px] items-center justify-center rounded-full border-4 border-white bg-linear-to-br from-brand-light to-brand-dark text-white shadow-[0_6px_14px_rgba(37,99,235,0.35)] transition active:scale-95"
        >
          <Icon name="scan" className="text-[28px]" />
        </NavLink>
        {tabsRight.map((item) => (
          <Tab key={item.to} item={item} forceActive={item.to === "/app/profil" && inProfile} />
        ))}
      </div>
    </nav>
  );
}

function Shell() {
  const { current, isLoading, error, refetch } = useWorkspace();
  return (
    <div className="min-h-screen md:flex">
      <aside className="hidden w-64 shrink-0 flex-col gap-6 border-r border-slate-200 bg-white p-5 md:flex">
        <Logo />
        <nav className="flex flex-col gap-1" aria-label="Menu utama">
          {sidebar.map((item) => (
            <NavLink key={item.to} to={item.to} end={item.end} className={sidebarLinkClass}>
              <Icon name={item.icon} className="text-xl" />
              {item.label}
            </NavLink>
          ))}
          <div className="my-2 h-px bg-slate-200" />
          {secondary.map((item) => (
            <NavLink key={item.to} to={item.to} className={sidebarLinkClass}>
              <Icon name={item.icon} className="text-xl" />
              {item.label}
            </NavLink>
          ))}
        </nav>
      </aside>
      <BroadcastPopup />

      <div className="min-w-0 flex-1 pb-28 md:pb-0">
        {/* Desktop top bar; on phones each page header carries these. */}
        <header className="sticky top-0 z-10 hidden items-center justify-end gap-2 border-b border-slate-200 bg-white/90 px-5 py-3 backdrop-blur md:flex">
          <WorkspaceChip />
          <NotificationBell />
        </header>
        <main className="mx-auto max-w-5xl px-4 md:px-8 md:py-6">
          {isLoading ? (
            <Loading />
          ) : error ? (
            <div className="pt-6 md:pt-0">
              <ErrorBox error={error} onRetry={refetch} />
            </div>
          ) : current ? (
            <Outlet />
          ) : (
            <div className="pt-6 md:pt-0">
              <ErrorBox error={new Error("Workspace tidak ditemukan.")} onRetry={refetch} />
            </div>
          )}
        </main>
      </div>

      <BottomNav />
    </div>
  );
}

/** Everything under /app: signed in only, inside a selected workspace. */
export default function AppLayout() {
  const { status } = useSession();
  const location = useLocation();
  if (status === "loading") return <Loading label="Menyiapkan…" />;
  if (status === "signedOut") return <Navigate to="/masuk" replace state={{ from: location.pathname }} />;
  return (
    <WorkspaceProvider>
      <Shell />
    </WorkspaceProvider>
  );
}
