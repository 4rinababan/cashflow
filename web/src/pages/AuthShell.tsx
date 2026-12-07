import type { ReactNode } from "react";
import { Link } from "react-router";
import { Logo } from "../components/ui";
import { PoweredBy } from "../components/Splash";

export default function AuthShell({ title, subtitle, children }: { title: string; subtitle: string; children: ReactNode }) {
  return (
    <div className="flex min-h-screen flex-col items-center justify-center bg-gradient-to-br from-brand-light/10 via-white to-accent/10 px-4 py-10">
      <Link to="/" className="mb-8" aria-label="Beranda Catetin">
        <Logo className="h-10" />
      </Link>
      <div className="w-full max-w-md rounded-3xl bg-white p-7 shadow-xl ring-1 ring-slate-200/70">
        <h1 className="text-2xl font-bold tracking-tight text-navy">{title}</h1>
        <p className="mt-1 text-sm text-slate-500">{subtitle}</p>
        <div className="mt-6">{children}</div>
      </div>
      <PoweredBy className="mt-8" />
    </div>
  );
}
