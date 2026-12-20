import { useState, type FormEvent, type ReactNode } from "react";
import type { NewExternal } from "@/api/desktop";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

// RefKind is how the new external is pinned (`nipa externals add`): the
// default branch's head, a branch's head (pinned, bump moves it), a branch
// followed without a pin (--float), a tag or a commit.
export type RefKind = "default" | "branch" | "float" | "tag" | "commit";

export type AddExternalForm = {
  path: string;
  url: string;
  kind: RefKind;
  ref: string;
  root: string;
  sparse: string;
  optional: boolean;
};

export const emptyForm: AddExternalForm = { path: "", url: "", kind: "default", ref: "", root: "", sparse: "", optional: false };

// formReady: path and URL are set, and the version when the kind needs one.
export const formReady = (f: AddExternalForm): boolean => !!f.path.trim() && !!f.url.trim() && (f.kind === "default" || !!f.ref.trim());

// splitSparse turns "a, b,,c" into ["a", "b", "c"].
export const splitSparse = (text: string): string[] =>
  text
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);

// toNewExternal maps the form to the AddExternal input.
export function toNewExternal(f: AddExternalForm): NewExternal {
  const ref = f.ref.trim();
  const out: NewExternal = { path: f.path.trim(), url: f.url.trim() };
  if (f.kind === "branch") out.branch = ref;
  if (f.kind === "float") Object.assign(out, { branch: ref, float: true });
  if (f.kind === "tag") out.tag = ref;
  if (f.kind === "commit") out.commit = ref;
  if (f.root.trim()) out.root = f.root.trim();
  const sparse = splitSparse(f.sparse);
  if (sparse.length) out.sparse = sparse;
  if (f.optional) out.optional = true;
  return out;
}

const kindOptions = (): { id: RefKind; label: string; hint?: string }[] => [
  { id: "default", label: translate("addExternal.kindDefault"), hint: translate("addExternal.kindDefaultHint") },
  { id: "branch", label: translate("addExternal.kindBranch"), hint: translate("addExternal.kindBranchHint") },
  { id: "float", label: translate("addExternal.kindFloat"), hint: translate("addExternal.kindFloatHint") },
  { id: "tag", label: translate("addExternal.kindTag") },
  { id: "commit", label: translate("addExternal.kindCommit") },
];

const refLabel = (kind: RefKind): string => {
  if (kind === "tag") return translate("addExternal.tag");
  if (kind === "commit") return translate("addExternal.commit");
  return translate("addExternal.branch");
};

type Props = {
  busy?: boolean;
  onAdd: (input: NewExternal) => void;
  onCancel: () => void;
};

// AddExternalDialog asks for a new external's mount path, URL, pin and
// options, like `nipa externals add`.
export function AddExternalDialog({ busy, onAdd, onCancel }: Props) {
  const { t } = useTranslation();
  const [form, setForm] = useState<AddExternalForm>(emptyForm);
  const set = (patch: Partial<AddExternalForm>) => setForm((f) => ({ ...f, ...patch }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (formReady(form)) onAdd(toNewExternal(form));
  };
  return (
    <div role="presentation" className="fixed inset-0 z-40 flex items-center justify-center bg-black/40 p-4" onKeyDown={(e) => e.key === "Escape" && onCancel()}>
      <form role="dialog" aria-modal="true" aria-labelledby="add-external-title" onSubmit={submit} className="w-full max-w-md space-y-3 rounded-lg border border-border bg-card p-5 shadow-xl">
        <h2 id="add-external-title" className="text-sm font-semibold">
          {t("addExternal.title")}
        </h2>
        <p className="text-xs text-muted-foreground">{t("addExternal.note")}</p>
        <Field label={t("addExternal.path")}>
          <input autoFocus value={form.path} onChange={(e) => set({ path: e.target.value })} placeholder={t("addExternal.pathPlaceholder")} className={inputClass} />
        </Field>
        <Field label={t("addExternal.url")}>
          <input value={form.url} onChange={(e) => set({ url: e.target.value })} placeholder={t("addExternal.urlPlaceholder")} className={inputClass} />
        </Field>
        <div className="space-y-1 text-[12px]">
          <span className="text-muted-foreground">{t("addExternal.version")}</span>
          <Select value={form.kind} options={kindOptions()} onChange={(kind) => set({ kind })} label={t("addExternal.version")} className="w-full" />
        </div>
        {form.kind !== "default" && (
          <Field label={refLabel(form.kind)}>
            <input value={form.ref} onChange={(e) => set({ ref: e.target.value })} className={inputClass} />
          </Field>
        )}
        <Field label={t("addExternal.root")}>
          <input value={form.root} onChange={(e) => set({ root: e.target.value })} placeholder={t("addExternal.rootPlaceholder")} className={inputClass} />
        </Field>
        <Field label={t("addExternal.sparse")}>
          <input value={form.sparse} onChange={(e) => set({ sparse: e.target.value })} placeholder={t("addExternal.sparsePlaceholder")} className={inputClass} />
        </Field>
        <label className="flex items-center gap-2 text-[12px]">
          <input type="checkbox" checked={form.optional} onChange={(e) => set({ optional: e.target.checked })} />
          {t("addExternal.optional")}
        </label>
        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" size="sm" onClick={onCancel}>
            {t("prompt.cancel")}
          </Button>
          <Button type="submit" size="sm" variant="primary" disabled={!formReady(form) || busy}>
            {t("addExternal.add")}
          </Button>
        </div>
      </form>
    </div>
  );
}

const inputClass = "w-full rounded-md border border-border bg-background px-2 py-1.5 font-mono text-[12px] outline-none focus:border-accent";

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="block space-y-1 text-[12px]">
      <span className="text-muted-foreground">{label}</span>
      {children}
    </label>
  );
}
