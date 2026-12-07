import { Icon, headerButtonClass } from "../../components/ui";
import { formatMonthLong, shiftMonth } from "../../lib/dates";

/**
 * "‹ Desember 2026 ›" for the page header, like the Android app. month is
 * the first day of the shown month; months after the current one are not
 * offered, since nothing can be recorded there yet.
 */
export function MonthSwitcher({ month, onChange }: { month: Date; onChange: (month: Date) => void }) {
  const next = shiftMonth(month, 1);
  const atCurrent = next > new Date();
  return (
    <div className="flex items-center justify-between gap-3 md:max-w-sm">
      <button type="button" className={headerButtonClass} aria-label="Bulan sebelumnya" onClick={() => onChange(shiftMonth(month, -1))}>
        <Icon name="chevronLeft" />
      </button>
      <p className="flex items-center gap-1.5 font-semibold" aria-live="polite">
        <Icon name="calendar" className="text-lg opacity-80" />
        {formatMonthLong(month)}
      </p>
      <button
        type="button"
        className={`${headerButtonClass} disabled:opacity-40`}
        aria-label="Bulan berikutnya"
        disabled={atCurrent}
        onClick={() => onChange(next)}
      >
        <Icon name="chevronRight" />
      </button>
    </div>
  );
}
