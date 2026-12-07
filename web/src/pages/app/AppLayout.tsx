import { NavLink, Navigate, Outlet, useLocation } from "react-router";
import { ErrorBox, Loading, Logo } from "../../components/ui";
import { useSession } from "../../session/session";
import { WorkspaceProvider, useWorkspace } from "../../session/workspace";
import { BroadcastPopup, NotificationBell } from "./broadcasts";

const nav = [
  { to: "/app", label: "Ringkasan", icon: "🏠", end: true },
  { to: "/app/transaksi", label: "Transaksi", icon: "🧾" },
  { to: "/app/laporan", label: "Laporan", icon: "📊" },
  { to: "/app/akun", label: "Akun", icon: "👛" },
  { to: "/app/profil", label: "Profil", icon: "👤" },
];

const secondary = [
  { to: "/app/kategori", label: "Kategori" },
  { to: "/app/workspace", label: "Workspace & anggota" },
];

function linkClass({ isActive }: { isActive: boolean }) {
  return `flex items-center gap-3 rounded-xl px-3 py-2 text-sm font-medium transition ${
    isActive ? "bg-brand/10 text-brand" : "text-slate-600 hover:bg-slate-100"
  }`;
}

function WorkspaceSwitcher() {
  const { workspaces, current, select } = useWorkspace();
  if (workspaces.length < 2 || !current) {
    return <p className="truncate text-sm font-semibold text-navy">{current?.name}</p>;
  }
  return (
    <select
      aria-label="Pilih workspace"
      value={current.id}
      onChange={(e) => select(e.target.value)}
      className="max-w-[12rem] truncate rounded-lg border border-slate-200 bg-white px-2 py-1 text-sm font-semibold text-navy"
    >
      {workspaces.map((w) => (
        <option key={w.id} value={w.id}>
          {w.name}
        </option>
      ))}
    </select>
  );
}

function Shell() {
  const { current, isLoading, error, refetch } = useWorkspace();
  return (
    <div className="min-h-screen md:flex">
      <aside className="hidden w-64 shrink-0 flex-col gap-6 border-r border-slate-200 bg-white p-5 md:flex">
        <Logo />
        <nav className="flex flex-col gap-1" aria-label="Menu utama">
          {nav.map((item) => (
            <NavLink key={item.to} to={item.to} end={item.end} className={linkClass}>
              <span aria-hidden="true">{item.icon}</span>
              {item.label}
            </NavLink>
          ))}
          <div className="my-2 h-px bg-slate-200" />
          {secondary.map((item) => (
            <NavLink key={item.to} to={item.to} className={linkClass}>
              {item.label}
            </NavLink>
          ))}
        </nav>
      </aside>
      <BroadcastPopup />

      <div className="min-w-0 flex-1 pb-24 md:pb-0">
        <header className="sticky top-0 z-10 flex items-center justify-between gap-3 border-b border-slate-200 bg-white/90 px-5 py-3 backdrop-blur">
          <span className="md:hidden">
            <Logo className="h-7" />
          </span>
          <div className="ml-auto flex items-center gap-2 text-sm text-slate-500">
            <span className="hidden sm:inline">Workspace:</span>
            <WorkspaceSwitcher />
            <NotificationBell />
          </div>
        </header>
        <main className="mx-auto max-w-5xl px-4 py-6 md:px-8">
          {isLoading ? (
            <Loading />
          ) : error ? (
            <ErrorBox error={error} onRetry={refetch} />
          ) : current ? (
            <Outlet />
          ) : (
            <ErrorBox error={new Error("Workspace tidak ditemukan.")} onRetry={refetch} />
          )}
        </main>
      </div>

      <nav
        aria-label="Menu utama"
        className="fixed inset-x-0 bottom-0 z-10 grid grid-cols-5 border-t border-slate-200 bg-white pb-[env(safe-area-inset-bottom)] md:hidden"
      >
        {nav.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            end={item.end}
            className={({ isActive }) =>
              `flex flex-col items-center gap-0.5 py-2 text-[11px] font-medium ${isActive ? "text-brand" : "text-slate-500"}`
            }
          >
            <span aria-hidden="true" className="text-lg">
              {item.icon}
            </span>
            {item.label}
          </NavLink>
        ))}
      </nav>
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
