import { useEffect, useId, useRef, useState, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactNode, type SelectHTMLAttributes } from "react";
import { Link } from "react-router";
import { userMessage } from "../lib/errors";

type Variant = "primary" | "soft" | "secondary" | "ghost" | "danger";

const variants: Record<Variant, string> = {
  primary: "bg-brand text-white hover:bg-brand-dark disabled:bg-brand/50",
  soft: "bg-brand/10 text-brand-dark hover:bg-brand/15 disabled:opacity-50",
  secondary: "bg-white text-brand ring-1 ring-inset ring-brand/30 hover:bg-brand/5 disabled:opacity-50",
  ghost: "text-brand hover:bg-brand/5 disabled:opacity-50",
  danger: "bg-white text-red-600 ring-1 ring-inset ring-red-200 hover:bg-red-50 disabled:opacity-50",
};

export function Button({
  variant = "primary",
  busy = false,
  className = "",
  children,
  disabled,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; busy?: boolean }) {
  return (
    <button
      type="button"
      {...props}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      className={`inline-flex items-center justify-center gap-2 rounded-xl px-4 py-2.5 text-sm font-semibold transition disabled:cursor-not-allowed ${variants[variant]} ${className}`}
    >
      {busy && <Spinner className="h-4 w-4" />}
      {children}
    </button>
  );
}

export function Spinner({ className = "h-6 w-6" }: { className?: string }) {
  return (
    <svg className={`animate-spin ${className}`} viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <circle cx="12" cy="12" r="10" stroke="currentColor" strokeOpacity="0.25" strokeWidth="4" />
      <path d="M22 12a10 10 0 0 0-10-10" stroke="currentColor" strokeWidth="4" strokeLinecap="round" />
    </svg>
  );
}

export function Field({ label, hint, ...props }: InputHTMLAttributes<HTMLInputElement> & { label: string; hint?: string }) {
  const id = useId();
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium text-slate-700">
        {label}
      </label>
      <input
        id={id}
        {...props}
        className="block w-full rounded-xl border border-slate-200 bg-white px-3.5 py-2.5 text-sm shadow-sm placeholder:text-slate-400 focus:border-brand focus:outline-none focus:ring-2 focus:ring-brand/20"
      />
      {hint && <p className="text-xs text-slate-500">{hint}</p>}
    </div>
  );
}

/** A password input with a show/hide toggle (the eye button). */
export function PasswordField({ label, hint, ...props }: Omit<InputHTMLAttributes<HTMLInputElement>, "type"> & { label: string; hint?: string }) {
  const id = useId();
  const [visible, setVisible] = useState(false);
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium text-slate-700">
        {label}
      </label>
      <div className="relative">
        <input
          id={id}
          {...props}
          type={visible ? "text" : "password"}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          className="block w-full rounded-xl border border-slate-200 bg-white py-2.5 pl-3.5 pr-11 text-sm shadow-sm placeholder:text-slate-400 focus:border-brand focus:outline-none focus:ring-2 focus:ring-brand/20"
        />
        <button
          type="button"
          onClick={() => setVisible((v) => !v)}
          aria-label={visible ? "Sembunyikan kata sandi" : "Tampilkan kata sandi"}
          aria-pressed={visible}
          aria-controls={id}
          className="absolute inset-y-0 right-0 flex w-11 items-center justify-center rounded-r-xl text-slate-400 hover:text-slate-600 focus:outline-none focus-visible:text-brand"
        >
          <EyeIcon off={visible} />
        </button>
      </div>
      {hint && <p className="text-xs text-slate-500">{hint}</p>}
    </div>
  );
}

function EyeIcon({ off }: { off: boolean }) {
  return (
    <svg className="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z" />
      <circle cx="12" cy="12" r="3" />
      {off && <path d="M3 3l18 18" />}
    </svg>
  );
}

export function SelectField({ label, children, ...props }: SelectHTMLAttributes<HTMLSelectElement> & { label: string }) {
  const id = useId();
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium text-slate-700">
        {label}
      </label>
      <select
        id={id}
        {...props}
        className="block w-full rounded-xl border border-slate-200 bg-white px-3 py-2.5 text-sm shadow-sm focus:border-brand focus:outline-none focus:ring-2 focus:ring-brand/20"
      >
        {children}
      </select>
    </div>
  );
}

export function Card({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <section className={`rounded-2xl bg-white p-5 shadow-sm ring-1 ring-slate-200/70 ${className}`}>{children}</section>;
}

export function ErrorBox({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null;
  return (
    <div role="alert" className="flex items-start justify-between gap-3 rounded-xl bg-red-50 px-4 py-3 text-sm text-red-700">
      <span>{userMessage(error)}</span>
      {onRetry && (
        <button type="button" onClick={onRetry} className="shrink-0 font-semibold underline">
          Coba lagi
        </button>
      )}
    </div>
  );
}

export function Loading({ label = "Memuat…" }: { label?: string }) {
  return (
    <div className="flex items-center justify-center gap-3 py-10 text-slate-500" role="status">
      <Spinner />
      <span className="text-sm">{label}</span>
    </div>
  );
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="rounded-2xl border border-dashed border-slate-300 px-6 py-10 text-center">
      <p className="font-semibold text-slate-700">{title}</p>
      {children && <div className="mt-2 text-sm text-slate-500">{children}</div>}
    </div>
  );
}

// Material Icons Round code points, the same glyphs as the Android app
// (Catetin.Mobile Services/Icons.cs). public/fonts/material-icons-round.woff2
// is subset to exactly these; regenerate it when adding one (web/README.md).
const glyphs = {
  home: "",
  receipt: "",
  chart: "",
  person: "",
  scan: "",
  add: "",
  back: "",
  income: "",
  expense: "",
  wallet: "",
  category: "",
  logout: "",
  group: "",
  chevronRight: "",
  chevronLeft: "",
  calendar: "",
  camera: "",
  gallery: "",
  delete: "",
  edit: "",
  check: "",
  error: "",
  warning: "",
  workspaces: "",
  lock: "",
  key: "",
  bell: "",
  close: "",
  pieChart: "",
  insights: "",
  savings: "",
} as const;

export type IconName = keyof typeof glyphs;

/** One Material Icons Round glyph; decorative, so name the control around it. */
export function Icon({ name, className = "text-2xl" }: { name: IconName; className?: string }) {
  return (
    <span aria-hidden="true" className={`icon ${className}`}>
      {glyphs[name]}
    </span>
  );
}

/** Round translucent button on the blue header (plain on desktop, where the header is white). */
export const headerButtonClass =
  "relative flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-white/20 text-white transition hover:bg-white/30 md:bg-white md:text-navy md:ring-1 md:ring-slate-200 md:hover:bg-slate-50";

/**
 * The page header. On phones it is the app's blue gradient band with a
 * rounded bottom edge, flush with the screen top; from md up it is a plain
 * title row under the desktop top bar. overlap leaves room for a card that
 * is pulled up over the band (the home balance card).
 */
export function PageHeader({
  title,
  eyebrow,
  subtitle,
  back,
  leading,
  trailing,
  overlap = false,
  children,
}: {
  title: string;
  eyebrow?: string;
  subtitle?: string;
  back?: string;
  leading?: ReactNode;
  trailing?: ReactNode;
  overlap?: boolean;
  children?: ReactNode;
}) {
  return (
    <header
      className={`-mx-4 mb-5 rounded-b-[28px] bg-linear-to-br from-brand-light to-brand-dark px-5 pt-[calc(env(safe-area-inset-top)+1.25rem)] text-white ${
        overlap ? "pb-[5.25rem]" : "pb-6"
      } md:mx-0 md:mb-6 md:rounded-none md:bg-none md:p-0 md:text-navy`}
    >
      <div className="flex items-center gap-3">
        {back && (
          <Link to={back} aria-label="Kembali" className={`${headerButtonClass} md:hidden`}>
            <Icon name="back" />
          </Link>
        )}
        {leading}
        <div className="min-w-0 flex-1">
          {eyebrow && <p className="text-[13px] text-white/85 md:text-sm md:text-slate-500">{eyebrow}</p>}
          <h1 className="truncate text-xl font-bold md:text-2xl md:tracking-tight">{title}</h1>
          {subtitle && <p className="truncate text-[13px] text-white/85 md:text-sm md:text-slate-500">{subtitle}</p>}
        </div>
        {trailing}
      </div>
      {children && <div className="mt-4">{children}</div>}
    </header>
  );
}

/** A row of pill toggles (one selected), like the filter chips in the app. */
export function Pills<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: readonly { value: T; label: string }[];
  value: T;
  onChange: (value: T) => void;
}) {
  return (
    <div role="group" aria-label={label} className="flex gap-2 overflow-x-auto">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={value === o.value}
          onClick={() => onChange(o.value)}
          className={`shrink-0 rounded-full px-4 py-1.5 text-sm font-semibold transition ${
            value === o.value ? "bg-brand text-white shadow-sm" : "bg-white text-slate-600 ring-1 ring-inset ring-slate-200 hover:bg-slate-50"
          }`}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/**
 * A modal on the native <dialog>: focus trap, Escape to close and inert
 * background come from the browser.
 */
export function Modal({ open, title, onClose, children }: { open: boolean; title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (open && !dialog.open) dialog.showModal();
    if (!open && dialog.open) dialog.close();
  }, [open]);
  return (
    <dialog
      ref={ref}
      onClose={onClose}
      aria-labelledby="modal-title"
      className="m-auto w-[min(32rem,calc(100%-2rem))] rounded-2xl p-0 shadow-xl backdrop:bg-slate-900/40"
    >
      {open && (
        <div className="p-6">
          <div className="mb-4 flex items-center justify-between">
            <h2 id="modal-title" className="text-lg font-bold text-navy">
              {title}
            </h2>
            <button type="button" onClick={onClose} className="rounded-lg p-1 text-slate-500 hover:bg-slate-100" aria-label="Tutup">
              ✕
            </button>
          </div>
          {children}
        </div>
      )}
    </dialog>
  );
}

export function Logo({ className = "h-9" }: { className?: string }) {
  return (
    <span className={`inline-flex items-center gap-2 ${className}`}>
      <img src="/catetin-mark.svg" alt="" className="h-full w-auto" />
      <span className="text-xl font-extrabold tracking-tight text-navy">Catetin</span>
    </span>
  );
}
