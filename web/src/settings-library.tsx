import { useEffect, useRef, useState } from "react";
import { Package, Plug, Plus, Trash2 } from "lucide-react";
import type { Translator } from "./i18n";
import {
  projectLibraryBindings,
  type LibraryDetail,
  type LibraryEntry,
  type LibraryMCP,
  type ManagedProject,
  type SettingsCommand,
} from "./settings-client";
import { SettingsBack, SettingsList } from "./settings-list";
import { usePendingSettingsSave } from "./settings-pending";
import {
  Card,
  Hint,
  PathField,
  Row,
  SettingsError,
  TextField,
  Toggle,
  submit,
  type PageProps,
} from "./settings-ui";

export type LibraryDraft = {
  entry: LibraryDetail;
  config: string;
  body: string;
  directory: string;
};

export function newLibraryEntry(kind: "mcp" | "skill"): LibraryDetail {
  return {
    id: "",
    kind,
    name: "",
    description: "",
    enabled: true,
    revision: "",
    ...(kind === "mcp"
      ? { mcp: { transport: "stdio" as const, command: "", args: [] } }
      : { skill: { name: "", description: "", files: [] } }),
    references: [],
  };
}

function encodeBody(value: string) {
  return btoa(
    Array.from(new TextEncoder().encode(value), (byte) =>
      String.fromCharCode(byte),
    ).join(""),
  );
}

export function libraryDraft(entry: LibraryDetail): LibraryDraft {
  const copy = structuredClone(entry);
  const file = copy.skill?.files.find((file) => file.path === "SKILL.md");
  return {
    entry: copy,
    config: JSON.stringify(copy.mcp ?? {}, null, 2),
    body: file
      ? new TextDecoder("utf-8", { fatal: true }).decode(
          Uint8Array.from(atob(file.content), (char) => char.charCodeAt(0)),
        )
      : "",
    directory: "",
  };
}

export function libraryEntryFromDraft(draft: LibraryDraft): LibraryEntry {
  const { id, kind, name, description, enabled, revision } = draft.entry;
  const entry: LibraryEntry = {
    id,
    kind,
    name,
    description,
    enabled,
    revision,
  };
  if (kind === "mcp") {
    const config = JSON.parse(draft.config) as LibraryMCP;
    if (
      !config ||
      typeof config !== "object" ||
      Array.isArray(config) ||
      !["stdio", "http"].includes(config.transport)
    )
      throw new Error("Invalid MCP configuration.");
    const keys = ["transport", "command", "args", "env", "url", "headers"];
    if (
      Object.keys(config).some((key) => !keys.includes(key)) ||
      (config.command !== undefined && typeof config.command !== "string") ||
      (config.url !== undefined && typeof config.url !== "string") ||
      (config.args !== undefined &&
        (!Array.isArray(config.args) ||
          config.args.some((value) => typeof value !== "string")))
    )
      throw new Error("Invalid MCP configuration.");
    for (const value of [config.env, config.headers])
      if (
        value !== undefined &&
        (!value ||
          typeof value !== "object" ||
          Array.isArray(value) ||
          Object.values(value).some((item) => typeof item !== "string"))
      )
        throw new Error("Invalid MCP configuration.");
    entry.mcp = config;
  } else if (!draft.directory.trim()) {
    // 编辑正文时只替换 SKILL.md，其他资源和可执行标记保持原样。
    const files = draft.entry.skill?.files ?? [];
    const original = files.find((file) => file.path === "SKILL.md");
    entry.skill = {
      // 原生名称与说明由 SKILL.md 解析，不将资源库显示元数据覆盖进去。
      name: "",
      description: "",
      files: [
        ...files.filter((file) => file.path !== "SKILL.md"),
        {
          path: "SKILL.md",
          content: encodeBody(draft.body),
          executable: original?.executable ?? false,
        },
      ],
    };
  }
  return entry;
}

export function librarySaveCommand(draft: LibraryDraft): SettingsCommand {
  const item = libraryEntryFromDraft(draft);
  return draft.directory.trim()
    ? { kind: "import-library-skill", item, path: draft.directory.trim() }
    : { kind: "save-library", item };
}

function libraryDraftChanged(draft: LibraryDraft, original: LibraryDraft) {
  if (
    draft.config !== original.config ||
    draft.directory !== original.directory
  )
    return true;
  try {
    return (
      JSON.stringify(librarySaveCommand(draft)) !==
      JSON.stringify(librarySaveCommand(original))
    );
  } catch {
    return true;
  }
}

export function LibraryEditor({
  draft,
  projects = [],
  onChange,
  t,
}: {
  draft: LibraryDraft;
  projects?: ManagedProject[];
  onChange: (draft: LibraryDraft) => void;
  t: Translator;
}) {
  const entry = draft.entry;
  const references = entry.id
    ? projects.filter((project) =>
        projectLibraryBindings(project)[
          entry.kind === "mcp" ? "mcps" : "skills"
        ].includes(entry.id),
      )
    : [];
  const update = (value: Partial<LibraryDetail>) =>
    onChange({ ...draft, entry: { ...entry, ...value } });
  return (
    <>
      <Card title={t(entry.kind === "mcp" ? "MCPs" : "Skills")}>
        <TextField
          title={t("Name")}
          value={entry.name}
          onChange={(name) => update({ name })}
          required
        />
        <TextField
          title={t("Description")}
          value={entry.description ?? ""}
          onChange={(description) => update({ description })}
        />
        <Row title={t("Enabled")}>
          <Toggle
            label={t("Enabled")}
            value={entry.enabled}
            onChange={(enabled) => update({ enabled })}
          />
        </Row>
        {entry.kind === "mcp" ? (
          <Row title={t("MCP configuration (JSON)")} wide>
            <textarea
              aria-label={t("MCP configuration (JSON)")}
              rows={12}
              value={draft.config}
              onChange={(event) =>
                onChange({ ...draft, config: event.target.value })
              }
              spellCheck={false}
              required
            />
          </Row>
        ) : (
          <>
            <PathField
              title={t("Import local Skill directory")}
              kind="directory"
              value={draft.directory}
              onChange={(directory) => onChange({ ...draft, directory })}
              t={t}
            />
            <Row title={t("SKILL.md content")} wide>
              <textarea
                aria-label={t("SKILL.md content")}
                rows={16}
                value={draft.body}
                onChange={(event) =>
                  onChange({ ...draft, body: event.target.value })
                }
                disabled={!!draft.directory.trim()}
                required={!draft.directory.trim()}
              />
            </Row>
          </>
        )}
      </Card>
      {entry.kind === "mcp" && (
        <>
          <Hint>
            {t(
              "Omit env and headers to keep credentials; use {} to clear them. Values are never returned by the editor.",
            )}
          </Hint>
          {!!entry.env_keys?.length && (
            <Hint>
              {t("Configured environment keys: {keys}", {
                keys: entry.env_keys.join(", "),
              })}
            </Hint>
          )}
          {!!entry.header_keys?.length && (
            <Hint>
              {t("Configured header keys: {keys}", {
                keys: entry.header_keys.join(", "),
              })}
            </Hint>
          )}
        </>
      )}
      {entry.kind === "skill" && (
        <Hint>
          {t(
            "Import copies files without executing them. Leave the directory blank to edit SKILL.md and keep other files.",
          )}
        </Hint>
      )}
      <Hint>
        {t(
          "References take effect on the next safe turn. Existing skill context is not removed when unbound.",
        )}
      </Hint>
      <Card title={t("Referenced by projects")}>
        {references.length ? (
          references.map((project) => (
            <Row key={project.id} title={project.name} />
          ))
        ) : (
          <Row title={t("No project references.")} />
        )}
      </Card>
    </>
  );
}

function libraryEditorKey(entry: Pick<LibraryEntry, "id" | "kind">) {
  return entry.id ? `item:${entry.id}` : `new:${entry.kind}`;
}

// 每个访问过的资源在隐藏时仍保留自己的草稿、校验和待保存操作。
// 切换资源或新建类型不能覆盖其他资源的编辑内容。
function LibraryDraftEditor({
  entry,
  active,
  data,
  run,
  t,
  onSelect,
  onBack,
  onRemove,
  onSaved,
}: PageProps & {
  entry: LibraryDetail;
  active: boolean;
  onSelect: () => void;
  onBack: () => void;
  onRemove: () => void;
  onSaved: (entry: LibraryDetail) => void;
}) {
  const [draft, setDraft] = useState(() => libraryDraft(entry));
  const [original, setOriginal] = useState(draft);
  const [error, setError] = useState("");
  const [saveRequested, setSaveRequested] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  useEffect(() => {
    if (active && saveRequested) {
      setSaveRequested(false);
      form.current?.requestSubmit();
    }
  }, [active, saveRequested]);
  const save = async () => {
    setError("");
    try {
      const next = await run(librarySaveCommand(draft));
      if (!next?.saved_id) return;
      const saved = await run({ kind: "read-library", target: next.saved_id });
      if (saved?.library_detail) {
        const value = libraryDraft(saved.library_detail);
        setDraft(value);
        setOriginal(value);
        onSaved(saved.library_detail);
      }
    } catch (cause) {
      setError(
        cause instanceof SyntaxError
          ? "Invalid MCP configuration."
          : String(cause instanceof Error ? cause.message : cause),
      );
    }
  };
  usePendingSettingsSave({
    id: `library:${libraryEditorKey(entry)}`,
    section: "Library",
    title: `${t("Library")} · ${draft.entry.name || t(draft.entry.kind === "mcp" ? "New MCP" : "New Skill")}`,
    label: t(draft.directory.trim() ? "Import Skill" : "Save Library item"),
    dirty: !draft.entry.id || libraryDraftChanged(draft, original),
    save: () => {
      onSelect();
      // 先显示对应表单，再执行原生必填字段校验。
      setSaveRequested(true);
    },
    cancel: onRemove,
  });
  return (
    <div hidden={!active}>
      <SettingsBack label={t("Back to list")} onClick={onBack} />
      <form
        ref={form}
        className="settings-descriptions"
        onSubmit={(event) => submit(event, () => void save())}
      >
        <LibraryEditor
          draft={draft}
          projects={data.projects}
          onChange={setDraft}
          t={t}
        />
        <SettingsError message={error} t={t} />
        {draft.entry.id && (
          <button
            type="button"
            onClick={async () => {
              const next = await run({
                kind: "delete-library",
                target: draft.entry.id,
              });
              if (next) onRemove();
            }}
          >
            <Trash2 size={15} />
            {t("Delete Library item")}
          </button>
        )}
        <button type="submit" hidden />
      </form>
    </div>
  );
}

export function LibraryPage({ data, run, t }: PageProps) {
  const [kind, setKind] = useState<"mcp" | "skill">("mcp");
  const [entries, setEntries] = useState<Record<string, LibraryDetail>>({});
  const [active, setActive] = useState("");
  const select = (entry: LibraryDetail) => {
    const key = libraryEditorKey(entry);
    setEntries((current) =>
      current[key] ? current : { ...current, [key]: entry },
    );
    setActive(key);
    setKind(entry.kind);
  };
  const read = async (id: string) => {
    const next = await run({ kind: "read-library", target: id });
    if (next?.library_detail) select(next.library_detail);
  };
  const remove = (key: string) => {
    setEntries((current) => {
      const next = { ...current };
      delete next[key];
      return next;
    });
    setActive((current) => (current === key ? "" : current));
  };
  const items = (data.library ?? []).filter((item) => item.kind === kind);
  return (
    <>
      {Object.entries(entries).map(([key, entry]) => (
        <LibraryDraftEditor
          key={key}
          entry={entry}
          active={active === key}
          data={data}
          run={run}
          t={t}
          onSelect={() => select(entry)}
          onBack={() => setActive("")}
          onRemove={() => remove(key)}
          onSaved={(saved) => {
            const savedKey = libraryEditorKey(saved);
            setEntries((current) => {
              const next = { ...current };
              delete next[key];
              next[savedKey] = saved;
              return next;
            });
            setActive((current) => (current === key ? savedKey : current));
          }}
        />
      ))}
      {!active && (
        <>
          <div
            className="settings-actions"
            role="group"
            aria-label={t("Library")}
          >
            {(["mcp", "skill"] as const).map((value) => (
              <button
                key={value}
                type="button"
                aria-pressed={kind === value}
                onClick={() => setKind(value)}
              >
                {t(value === "mcp" ? "MCPs" : "Skills")}
              </button>
            ))}
          </div>
          <SettingsList
            label={t(kind === "mcp" ? "MCPs" : "Skills")}
            summary={t("{count} Library items", { count: items.length })}
            empty={t("No Library items yet.")}
            items={items.map((item) => ({
              id: item.id,
              title: item.name,
              description: item.description ?? "",
              status: t(item.enabled ? "Enabled" : "Disabled"),
              icon: kind === "mcp" ? <Plug size={18} /> : <Package size={18} />,
            }))}
            onSelect={(id) => {
              const entry = entries[`item:${id}`];
              if (entry) select(entry);
              else void read(id);
            }}
            action={
              <button
                type="button"
                className="settings-primary"
                data-new-entity
                onClick={() => select(newLibraryEntry(kind))}
              >
                <Plus size={15} />
                {t(kind === "mcp" ? "New MCP" : "New Skill")}
              </button>
            }
          />
          <Hint>
            {t(
              "Library is managed only on this Desktop. Web and Android show project summaries, not credentials.",
            )}
          </Hint>
        </>
      )}
    </>
  );
}
