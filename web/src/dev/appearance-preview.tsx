import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { PaletteAuditPreview } from "./palette-audit-preview";
import {
  appearancePreferences,
  useAppearance,
  useAppearancePreferences,
} from "../appearance";
import {
  appearanceGroups,
  createAppearanceDraft,
  type AppearancePreferences,
  type AppearanceGroup,
} from "../appearance-preferences";

const fields = [
  ["reading", "reading_font", "阅读字体", ["system", "serif"]],
  ["reading", "reading_spacing", "阅读行距", ["compact", "normal", "relaxed"]],
  ["reading", "reading_width", "阅读栏宽", ["narrow", "normal", "wide"]],
  ["code", "code_size", "代码字号", ["smaller", "inherit", "larger"]],
  ["code", "code_theme", "代码配色", ["auto", "light", "dark"]],
  ["layout", "density", "界面密度", ["compact", "normal", "comfortable"]],
  ["layout", "corner_style", "圆角策略", ["subtle", "normal", "rounded"]],
  ["accessibility", "contrast", "增强对比度", ["system", "more"]],
  ["accessibility", "motion", "减少动态效果", ["system", "reduce"]],
  ["accessibility", "transparency", "减少透明效果", ["system", "reduce"]],
] as const;
export function AppearancePreviewControls({
  enabled,
  onPreview,
}: {
  enabled: boolean;
  onPreview: (palette?: AppearancePreferences["palette"]) => void;
}) {
  const store = appearancePreferences();
  const preference = useAppearancePreferences();
  const snapshot = useAppearance();
  const [editing, setEditing] = useState(false);
  return (
    <section aria-label="P2 外观机制实验">
      <h2>P2 外观机制实验</h2>
      <p>仅使用隔离内存偏好；正式设置、主题派生算法与对比度验收尚未开放。</p>
      <div className="tp-control-row">
        {fields.map(([group, field, label, options]) => (
          <label key={field}>
            {label}
            <select
              aria-label={label}
              disabled={!enabled}
              value={
                (preference.preferences[group] as Record<string, string>)[field]
              }
              onChange={(event) => {
                void store
                  .update(group, { [field]: event.target.value })
                  .catch(() => {});
              }}
            >
              {options.map((option) => (
                <option key={option}>{option}</option>
              ))}
            </select>
          </label>
        ))}
        <button
          type="button"
          disabled={!enabled || editing}
          onClick={() => setEditing(true)}
        >
          编辑配色草稿
        </button>
        {appearanceGroups.map((group) => (
          <button
            key={group}
            type="button"
            disabled={!enabled}
            onClick={() => {
              void store.reset(group).catch(() => {});
            }}
          >
            恢复 {group} 组
          </button>
        ))}
      </div>
      <p role="status">
        外观保存：{preference.status}；颜色版本 {snapshot.paletteRevision}
        ；文字版本 {snapshot.typographyRevision}；布局版本{" "}
        {snapshot.layoutRevision}。
      </p>
      {preference.error && <p role="alert">{preference.error}</p>}
      <PaletteAuditPreview />
      {editing && (
        <PaletteDraft
          onPreview={onPreview}
          onClose={() => {
            onPreview(undefined);
            setEditing(false);
          }}
        />
      )}
    </section>
  );
}
function PaletteDraft({
  onPreview,
  onClose,
}: {
  onPreview: (palette?: AppearancePreferences["palette"]) => void;
  onClose: () => void;
}) {
  const [draft] = useState(() =>
    createAppearanceDraft(appearancePreferences(), "palette"),
  );
  const snapshot = useSyncExternalStore(
    draft.subscribe,
    draft.getSnapshot,
    draft.getSnapshot,
  );
  const [variant, setVariant] = useState<"light" | "dark">("light");
  const pending = useRef<
    { variant: "light" | "dark"; color: string } | undefined
  >(undefined);
  const frame = useRef<number | undefined>(undefined);
  const [saving, setSaving] = useState(false);
  const flush = () => {
    if (!pending.current) return;
    const { variant: selected, color } = pending.current;
    pending.current = undefined;
    const current = draft.getSnapshot()
      .value as AppearancePreferences["palette"];
    draft.edit({
      theme_style: "custom",
      custom_colors: {
        base: current.custom_colors?.base ?? "spool",
        ...current.custom_colors,
        [selected]: { ...current.custom_colors?.[selected], background: color },
      },
    });
    onPreview(draft.getSnapshot().value as AppearancePreferences["palette"]);
  };
  useEffect(
    () => () => {
      if (frame.current !== undefined) cancelAnimationFrame(frame.current);
      draft.cancel();
    },
    [draft],
  );
  useEffect(() => {
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !saving) onClose();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [onClose, saving]);
  const value = snapshot.value as AppearancePreferences["palette"];
  const apply = async (confirm = false) => {
    if (frame.current !== undefined) cancelAnimationFrame(frame.current);
    flush();
    setSaving(true);
    try {
      await draft.apply(confirm);
      onClose();
    } catch {
      /* 保留草稿和错误，允许重试。 */
    } finally {
      setSaving(false);
    }
  };
  return (
    <div
      aria-label="开发配色草稿"
      onKeyDown={(event) => {
        if (event.key === "Escape" && !saving) onClose();
      }}
    >
      <div className="tp-control-row">
        <label>
          草稿变体
          <select
            aria-label="草稿变体"
            disabled={saving}
            value={variant}
            onChange={(event) =>
              setVariant(event.target.value as "light" | "dark")
            }
          >
            <option value="light">light</option>
            <option value="dark">dark</option>
          </select>
        </label>
        <label>
          草稿背景
          <input
            type="color"
            aria-label="草稿背景"
            disabled={saving}
            value={
              value.custom_colors?.[variant]?.background ??
              (variant === "light" ? "#F6F6F3" : "#1E1E1E")
            }
            onInput={(event) => {
              pending.current = { variant, color: event.currentTarget.value };
              if (frame.current !== undefined)
                cancelAnimationFrame(frame.current);
              frame.current = requestAnimationFrame(() => {
                frame.current = undefined;
                flush();
              });
            }}
          />
        </label>
        <button
          type="button"
          disabled={saving}
          onClick={() => {
            void apply();
          }}
        >
          应用配色草稿
        </button>
        <button type="button" disabled={saving} onClick={onClose}>
          取消配色草稿
        </button>
        {snapshot.conflict && (
          <>
            <button
              type="button"
              disabled={saving}
              onClick={() => {
                draft.reload();
                onPreview(undefined);
              }}
            >
              重新加载配色
            </button>
            <button
              type="button"
              disabled={saving}
              onClick={() => {
                void apply(true);
              }}
            >
              确认覆盖配色
            </button>
          </>
        )}
      </div>
      {snapshot.conflict && (
        <p role="alert">其他窗口已修改配色，当前草稿已保留。</p>
      )}
      {snapshot.error && <p role="alert">{snapshot.error}</p>}
    </div>
  );
}
