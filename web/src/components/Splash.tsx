import { useEffect, useState, type ReactNode } from "react";

// Once per browser session: the Ryuga brand, then Catetin, each swept by a
// sharp light. A tap skips it; with "reduce motion" the logos show still.
const SEEN_KEY = "catetin.splashSeen";
const PHASE_MS = 1300;

type Phase = "ryuga" | "catetin" | "done";

function alreadySeen(): boolean {
  try {
    return sessionStorage.getItem(SEEN_KEY) === "1";
  } catch {
    return false; // storage blocked: show it, it is only 2.6 s
  }
}

function markSeen(): void {
  try {
    sessionStorage.setItem(SEEN_KEY, "1");
  } catch {
    // storage blocked: the splash simply shows again next load
  }
}

export function Splash({ children }: { children: ReactNode }) {
  const [phase, setPhase] = useState<Phase>(() => (alreadySeen() ? "done" : "ryuga"));

  useEffect(() => {
    if (phase === "done") {
      markSeen();
      return;
    }
    const t = setTimeout(() => setPhase(phase === "ryuga" ? "catetin" : "done"), PHASE_MS);
    return () => clearTimeout(t);
  }, [phase]);

  if (phase === "done") return <>{children}</>;
  return (
    <>
      {/* The app mounts underneath, so it is ready when the splash ends. */}
      {children}
      <div
        className="fixed inset-0 z-50 flex cursor-pointer flex-col items-center justify-center bg-white"
        onClick={() => setPhase("done")}
        role="presentation"
      >
        {phase === "ryuga" ? (
          <div key="ryuga" className="splash-in shine">
            <img src="/ryuga-logo.png" alt="Ryuga Solusindo" className="w-[min(78vw,26rem)]" />
          </div>
        ) : (
          <div key="catetin" className="splash-in flex flex-col items-center gap-3">
            <div className="shine flex items-center gap-3">
              <img src="/catetin-mark.svg" alt="" className="h-16 w-16 sm:h-20 sm:w-20" />
              <span className="text-5xl font-extrabold tracking-tight text-brand sm:text-6xl">Catetin</span>
            </div>
            <p className="text-sm text-slate-500">Biar uang nggak cuma lewat</p>
          </div>
        )}
        <p className="absolute bottom-8 flex items-center gap-1.5 text-xs text-slate-400">
          Powered by <span className="font-semibold tracking-wide text-navy">RYUGA SOLUSINDO</span>
        </p>
        <span className="sr-only">Ketuk untuk melewati</span>
      </div>
    </>
  );
}

/** "Powered by" + the Ryuga logo, for the sign-in pages and the footer. */
export function PoweredBy({ className = "" }: { className?: string }) {
  return (
    <p className={`inline-flex items-center gap-2 text-xs text-slate-400 ${className}`}>
      <span>Powered by</span>
      <img src="/ryuga-logo.png" alt="RYUGA SOLUSINDO" className="h-7 w-auto" />
    </p>
  );
}
