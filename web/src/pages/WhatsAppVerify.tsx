import { useEffect, useRef, useState } from "react";
import { ApiError, NetworkError } from "../api/http";
import { Button, ErrorBox, Spinner } from "../components/ui";

const POLL_MS = 3000;

/** Only a wa.me link is ever opened, whatever the server sent. */
export function safeWaLink(link: string): string | null {
  try {
    const url = new URL(link);
    return url.protocol === "https:" && url.hostname === "wa.me" ? url.toString() : null;
  } catch {
    return null;
  }
}

/**
 * Polls while pending is set, until the server has the WhatsApp message (the
 * session change then redirects), the request expires or is unknown (stop is
 * called and the error kept), or pending is cleared. Network errors, 5xx and
 * 429 just retry.
 */
export function useWhatsAppPoll<T>(pending: T | null, poll: (pending: T) => Promise<unknown>, stop: () => void): unknown {
  const [pollError, setPollError] = useState<unknown>(null);
  const pollRef = useRef(poll);
  const stopRef = useRef(stop);
  pollRef.current = poll;
  stopRef.current = stop;

  useEffect(() => {
    if (!pending) return;
    setPollError(null);
    let stopped = false;
    let timer: number | undefined;
    const tick = async () => {
      try {
        const result = await pollRef.current(pending);
        if (stopped || result) return;
      } catch (err) {
        if (stopped) return;
        if (err instanceof ApiError && err.status < 500 && err.status !== 429) {
          stopRef.current();
          setPollError(err);
          return;
        }
        if (!(err instanceof NetworkError) && !(err instanceof ApiError)) setPollError(err);
      }
      timer = window.setTimeout(tick, POLL_MS);
    };
    timer = window.setTimeout(tick, POLL_MS);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [pending]);

  return pollError;
}

/** The "send this text on WhatsApp" step shared by signup and password reset. */
export function WhatsAppCodePanel({ message, waLink, pollError, onBack }: { message: string; waLink: string; pollError: unknown; onBack: () => void }) {
  const wa = safeWaLink(waLink);
  return (
    <div className="space-y-5">
      <div className="rounded-2xl bg-slate-50 py-5 text-center">
        <p className="font-mono text-2xl font-bold tracking-wider text-navy">{message}</p>
        <button type="button" className="mt-2 text-xs font-semibold text-brand hover:underline" onClick={() => void navigator.clipboard?.writeText(message)}>
          Salin teks
        </button>
      </div>
      {wa ? (
        <a
          href={wa}
          target="_blank"
          rel="noopener noreferrer"
          className="flex w-full items-center justify-center rounded-xl bg-[#25D366] px-4 py-3 font-semibold text-white hover:brightness-95"
        >
          Buka WhatsApp
        </a>
      ) : (
        <p className="text-sm text-slate-600">Kirim pesan di atas ke WhatsApp Catetin secara manual.</p>
      )}
      <div className="flex items-center justify-center gap-2 text-sm text-slate-500" role="status">
        <Spinner className="h-4 w-4" /> Menunggu pesan Anda…
      </div>
      <ErrorBox error={pollError} />
      <Button variant="ghost" className="w-full" onClick={onBack}>
        Ubah data
      </Button>
    </div>
  );
}
