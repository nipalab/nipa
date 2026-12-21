import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Folder, Loader2 } from "lucide-react";
import type { RemoteListing } from "@/api/desktop";
import { cn, errorMessage } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

type Loader = (path: string) => Promise<RemoteListing>;

type FolderPickerProps = {
  load: Loader;
  cacheKey: unknown[];
  // value is the chosen folder; "" is the project root.
  value: string;
  onChange: (path: string) => void;
};

// FolderPicker chooses one folder of a project on the server (an external's
// root=), browsing the tree one directory at a time.
export function FolderPicker({ load, cacheKey, value, onChange }: FolderPickerProps) {
  const { t } = useTranslation();
  return (
    <div role="radiogroup" aria-label={t("folderPicker.folders")} className="max-h-48 overflow-auto rounded-md border border-border bg-background p-1 text-[12px]">
      <label className="flex items-center gap-1.5 rounded px-1 py-0.5 hover:bg-muted">
        <input type="radio" checked={value === ""} onChange={() => onChange("")} className="accent-[var(--accent)]" />
        {t("folderPicker.wholeProject")}
      </label>
      <Level path="" depth={0} load={load} cacheKey={cacheKey} value={value} onChange={onChange} />
    </div>
  );
}

type LevelProps = { path: string; depth: number; load: Loader; cacheKey: unknown[]; value: string; onChange: (path: string) => void };

function Level({ path, depth, load, cacheKey, value, onChange }: LevelProps) {
  const { t } = useTranslation();
  const listing = useQuery({ queryKey: [...cacheKey, "tree", path], queryFn: () => load(path), staleTime: 60_000 });
  const pad = { paddingLeft: depth * 16 + 6 };
  if (listing.isPending) {
    return (
      <p className="flex items-center gap-1.5 py-1 text-muted-foreground" style={pad}>
        <Loader2 className="size-3 animate-spin" /> {t("folderPicker.loading")}
      </p>
    );
  }
  if (listing.isError) {
    return (
      <p className="py-1 text-danger" style={pad}>
        {errorMessage(listing.error)}
      </p>
    );
  }
  if (listing.data.dirs.length === 0 && depth > 0) {
    return (
      <p className="py-0.5 text-[11px] text-muted-foreground" style={pad}>
        {t("folderPicker.noSubfolders")}
      </p>
    );
  }
  return (
    <>
      {listing.data.dirs.map((d) => (
        <FolderRow key={d.path} name={d.name} path={d.path} depth={depth} load={load} cacheKey={cacheKey} value={value} onChange={onChange} />
      ))}
    </>
  );
}

function FolderRow({ name, path, depth, load, cacheKey, value, onChange }: Omit<LevelProps, "path"> & { name: string; path: string }) {
  // Folders on the way to the chosen one start open.
  const [open, setOpen] = useState(() => value.startsWith(`${path}/`));
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <div>
      <div className={cn("flex items-center gap-1 rounded py-0.5 hover:bg-muted", value === path && "bg-accent/15")} style={{ paddingLeft: depth * 16 }}>
        <button type="button" onClick={() => setOpen(!open)} aria-label={translate(open ? "folderPicker.collapse" : "folderPicker.expand", { path })} className="text-muted-foreground hover:text-foreground">
          <Chevron className="size-3.5" />
        </button>
        <label className="flex min-w-0 flex-1 items-center gap-1.5">
          <input type="radio" checked={value === path} onChange={() => onChange(path)} aria-label={path} className="accent-[var(--accent)]" />
          <Folder className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="truncate">{name}</span>
        </label>
      </div>
      {open && <Level path={path} depth={depth + 1} load={load} cacheKey={cacheKey} value={value} onChange={onChange} />}
    </div>
  );
}
