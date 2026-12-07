import { Icon } from "../../components/ui";
import { useWorkspace } from "../../session/workspace";

const chipClass =
  "relative flex max-w-[7.5rem] shrink-0 items-center gap-1 rounded-full bg-white/20 px-3 py-1.5 text-xs font-medium text-white md:max-w-[14rem] md:bg-slate-100 md:text-sm md:font-semibold md:text-navy";

/**
 * The current workspace as a pill, like the Android home header. With more
 * than one workspace the pill is a native select (invisible, on top), so
 * switching keeps the browser's own picker and keyboard handling.
 */
export function WorkspaceChip() {
  const { workspaces, current, select } = useWorkspace();
  if (!current) return null;
  const body = (
    <>
      <Icon name="workspaces" className="text-base" />
      <span className="truncate">{current.name}</span>
    </>
  );
  if (workspaces.length < 2) return <span className={chipClass}>{body}</span>;
  return (
    <label className={`${chipClass} cursor-pointer focus-within:ring-2 focus-within:ring-white/70 md:focus-within:ring-brand/40`}>
      {body}
      <select
        aria-label="Pilih workspace"
        value={current.id}
        onChange={(e) => select(e.target.value)}
        className="absolute inset-0 cursor-pointer opacity-0"
      >
        {workspaces.map((w) => (
          <option key={w.id} value={w.id}>
            {w.name}
          </option>
        ))}
      </select>
    </label>
  );
}
