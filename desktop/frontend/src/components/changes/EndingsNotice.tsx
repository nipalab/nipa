import { WrapText, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { FileChange, LineEndingReport } from "@/api/desktop";
import { endingWarnings } from "@/lib/endingReport";

type Props = { report?: LineEndingReport; staged: FileChange[]; onSelect: (path: string) => void; onDismiss: () => void };

// EndingsNotice warns about the line endings of the files just staged. It goes
// away by itself once none of the files it names is staged any more.
export function EndingsNotice({ report, staged, onSelect, onDismiss }: Props) {
  const { t } = useTranslation();
  const listed = new Set(staged.map((f) => f.path));
  const warnings = endingWarnings(report).filter((w) => w.examples.some((p) => listed.has(p)));
  if (warnings.length === 0) return null;
  return (
    <div role="status" aria-label={t("lineEndings.notice")} className="flex shrink-0 items-start gap-2 border-t border-border bg-sidebar px-3 py-2 text-[11px]">
      <WrapText className="mt-px size-3.5 shrink-0 text-warning" />
      <div className="max-h-28 min-w-0 flex-1 space-y-1 overflow-y-auto">
        {warnings.map((w) => (
          <div key={w.kind}>
            <p>{w.text}</p>
            <ul>
              {w.examples.map((path) => (
                <li key={path}>
                  <button type="button" title={path} onClick={() => onSelect(path)} className="block max-w-full truncate font-mono text-muted-foreground hover:text-foreground hover:underline">
                    {path}
                  </button>
                </li>
              ))}
              {w.more > 0 && <li className="text-muted-foreground">{t("lineEndings.more", { count: w.more })}</li>}
            </ul>
          </div>
        ))}
        <p className="text-muted-foreground">{t("lineEndings.hint")}</p>
      </div>
      <button type="button" onClick={onDismiss} aria-label={t("lineEndings.dismiss")} className="text-muted-foreground hover:text-foreground">
        <X className="size-3.5" />
      </button>
    </div>
  );
}
