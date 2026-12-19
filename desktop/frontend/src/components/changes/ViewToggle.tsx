import { List, ListTree } from "lucide-react";
import type { ChangesViewMode } from "@/lib/changeTree";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";

// ViewToggle switches a file list between the flat list and the folder tree.
export function ViewToggle({ mode, onMode }: { mode: ChangesViewMode; onMode: (mode: ChangesViewMode) => void }) {
  const { t } = useTranslation();
  const options = [
    { value: "list" as const, Icon: List, label: t("fileList.viewAsList") },
    { value: "tree" as const, Icon: ListTree, label: t("fileList.viewAsTree") },
  ];
  return (
    <div role="group" aria-label={t("fileList.changesLayout")} className="flex overflow-hidden rounded-md border border-border">
      {options.map(({ value, Icon, label }) => (
        <button
          key={value}
          type="button"
          aria-pressed={mode === value}
          aria-label={label}
          title={label}
          onClick={() => onMode(value)}
          className={cn("flex size-6 items-center justify-center text-muted-foreground hover:text-foreground", mode === value && "bg-accent-soft text-foreground")}
        >
          <Icon className="size-3.5" />
        </button>
      ))}
    </div>
  );
}
