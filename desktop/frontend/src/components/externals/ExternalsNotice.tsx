import { AlertTriangle, ArrowRight } from "lucide-react";
import type { External } from "@/api/desktop";
import { Button } from "@/components/ui/button";
import { needsAttention } from "@/lib/externals";
import { useTranslation } from "react-i18next";

// ExternalsNotice is the Changes tab's hint that some externals need a look
// (from the cheap status list), with a link to the Externals tab. Nothing
// when every external is fine.
export function ExternalsNotice({ externals, onShow }: { externals?: External[]; onShow?: () => void }) {
  const { t } = useTranslation();
  const count = (externals ?? []).filter(needsAttention).length;
  if (count === 0) return null;
  return (
    <div role="status" className="flex shrink-0 items-center gap-2 border-t border-border bg-sidebar px-3 py-1.5 text-[12px]">
      <AlertTriangle className="size-3.5 shrink-0 text-warning" />
      <span className="min-w-0 flex-1 truncate">{t("externalsNotice.attention", { count })}</span>
      {onShow && (
        <Button size="sm" variant="ghost" onClick={onShow}>
          {t("externalsNotice.show")}
          <ArrowRight />
        </Button>
      )}
    </div>
  );
}
