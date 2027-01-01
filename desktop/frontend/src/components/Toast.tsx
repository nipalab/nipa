import { useEffect } from "react";
import { X } from "lucide-react";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";

const SUCCESS_TIMEOUT_MS = 4000;
// A toast that offers something to click stays long enough to reach it.
const ACTION_TIMEOUT_MS = 10_000;

// warning is for an operation that succeeded with something to note. Like an
// error it stays until dismissed, but it is not announced as one.
export type ToastTone = "error" | "warning" | "success";

const dots: Record<ToastTone, string> = { error: "bg-danger", warning: "bg-warning", success: "bg-success" };

// ToastAction is a button in the toast, such as Undo; running it closes it.
export type ToastAction = { label: string; run: () => void };

type ToastProps = { message: string; tone?: ToastTone; action?: ToastAction; onDismiss: () => void };

export function Toast({ message, tone = "error", action, onDismiss }: ToastProps) {
  const { t } = useTranslation();
  useEffect(() => {
    if (tone !== "success") return;
    const timer = setTimeout(onDismiss, action ? ACTION_TIMEOUT_MS : SUCCESS_TIMEOUT_MS);
    return () => clearTimeout(timer);
  }, [tone, message, action, onDismiss]);

  return (
    <div
      role={tone === "error" ? "alert" : "status"}
      className="fixed bottom-4 right-4 z-50 flex max-w-sm items-start gap-3 rounded-lg border border-border bg-card p-3 text-xs shadow-lg"
    >
      <span className={cn("mt-0.5 size-2 shrink-0 rounded-full", dots[tone])} />
      <p className="min-w-0 flex-1 select-text wrap-anywhere">{message}</p>
      {action && (
        <button
          type="button"
          onClick={() => {
            onDismiss();
            action.run();
          }}
          className="shrink-0 font-medium text-accent hover:underline"
        >
          {action.label}
        </button>
      )}
      <button type="button" onClick={onDismiss} aria-label={t("toast.dismiss")} className="text-muted-foreground hover:text-foreground">
        <X className="size-3.5" />
      </button>
    </div>
  );
}
