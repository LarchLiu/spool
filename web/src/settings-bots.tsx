import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Copy, Download, Plus, Upload } from "lucide-react";
import { AvatarDialog } from "./avatar-dialog";
import { CustomSelect } from "./custom-select";
import { effortLabel } from "./i18n";
import { MarkdownMessage } from "./markdown-message";
import { permissionLabel } from "./permission-picker";
import { settingsCall } from "./settings-client";
import { SettingsBack, SettingsList } from "./settings-list";
import { usePendingSettingsSave } from "./settings-pending";
import {
  Card,
  Row,
  SettingsError,
  TextField,
  Toggle,
  type PageProps,
} from "./settings-ui";
import type { Bot } from "./taskflow/types";
import { UserAvatar } from "./user-avatar";
import { userName } from "./user-name";
import "./settings-bots.css";

const stages = {
  work: "Development assistant",
  review: "Review assistant",
  merge: "Merge assistant",
} as const;
const rights = {
  use: "Use assistant",
  inspect_config: "View configuration",
} as const;

function comparableDraft({
  system_prompt = "",
  timeout_seconds = 0,
  roles,
  projects,
  grants,
  ...bot
}: Bot) {
  return JSON.stringify({
    ...bot,
    system_prompt,
    timeout_seconds,
    roles: [...roles].sort(),
    projects: [...projects].sort(),
    grants: grants ?? [],
  });
}

export function AssistantsPage({ data, run, t }: PageProps) {
  const [draft, setDraft] = useState<Bot | null>(null);
  const [original, setOriginal] = useState<Bot | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [avatarOpen, setAvatarOpen] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [versions, setVersions] = useState<Bot[]>([]);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [deleteConfirm, setDeleteConfirm] = useState(false);
  const upload = useRef<HTMLInputElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const bots = data.bots || [];
  const dirty =
    !!draft &&
    (!draft.id ||
      !original ||
      comparableDraft(draft) !== comparableDraft(original));
  const agent = data.agents.find((a) => a.backend === draft?.backend);
  const model = agent?.catalog.models.find(
    (m) => m.model === (draft?.model || agent.catalog.defaultModel),
  );
  const update = (patch: Partial<Bot>) => {
    setDraft((old) => old && { ...old, ...patch });
  };
  const resetDraft = (bot: Bot | null) => {
    const value = bot ? structuredClone(bot) : null;
    setDraft(value);
    setOriginal(value);
  };
  const select = (bot: Bot | null) => {
    resetDraft(bot);
    setError("");
    setHistoryOpen(false);
    setVersions([]);
    setDeleteConfirm(false);
  };
  const fresh = (): Bot => ({
    id: "",
    owner_id: "server",
    version: 0,
    name: "",
    description: "",
    avatar_config: { style: "bottts", seed: "" },
    system_prompt: "",
    backend: "codex",
    model: "",
    reasoning_effort: "",
    permission_mode: "ask",
    timeout_seconds: 0,
    roles: ["work"],
    all_projects: true,
    projects: [],
    grants: [],
    disabled: false,
    archived: false,
    deleted: false,
  });
  useEffect(() => {
    if (!historyOpen || !draft?.id) return;
    let active = true;
    setHistoryLoading(true);
    void settingsCall<Bot[]>("BotVersions", draft.id)
      .then((value) => {
        if (active) setVersions(value);
      })
      .catch((e) => {
        if (active) setError(String(e));
      })
      .finally(() => {
        if (active) setHistoryLoading(false);
      });
    return () => {
      active = false;
    };
  }, [historyOpen, draft?.id, draft?.version]);
  const save = async (bot: Bot, imported = false) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const next = await run({
        kind: imported ? "import-bot" : "save-bot",
        bot,
      });
      const result = next?.bots.find((b) => b.id === next.saved_id);
      if (next && (bot.deleted || result?.deleted)) select(null);
      else if (result) resetDraft(result);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  usePendingSettingsSave({
    id: "assistant",
    section: "Assistants",
    title: `${t("Assistants")} · ${draft?.name || t("New assistant")}`,
    label: t("Save assistant"),
    dirty,
    save: () => form.current?.requestSubmit(),
    cancel: () => select(bots.find((bot) => bot.id === draft?.id) || null),
  });
  const exportBot = (full: boolean) => {
    const bot = bots.find((b) => b.id === draft?.id);
    if (!bot) return;
    const value = {
      ...bot,
      all_projects: false,
      projects: [],
      grants: [],
      ...(full ? {} : { system_prompt: "" }),
    };
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(value, null, 2)], { type: "application/json" }),
    );
    const link = document.createElement("a");
    link.href = url;
    link.download = "spool-bot.json";
    link.click();
    URL.revokeObjectURL(url);
  };
  return (
    <div className="settings-bots">
      <SettingsError message={error} t={t} onDismiss={() => setError("")} />
      {!draft ? (
        <>
          <SettingsList
            label={t("Assistants")}
            summary={t("Choose or create an assistant")}
            empty={t("No assistants yet")}
            action={
              <div className="settings-bot-actions">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => upload.current?.click()}
                >
                  <Upload size={14} />
                  {t("Import assistant")}
                </button>
                <button
                  type="button"
                  className="settings-primary"
                  disabled={busy}
                  onClick={() => select(fresh())}
                >
                  <Plus size={15} />
                  {t("New assistant")}
                </button>
              </div>
            }
            items={bots.map((bot) => ({
              id: bot.id,
              title: bot.name,
              description: `${bot.backend === "codex" ? "Codex" : "Claude Code"} · ${bot.model || t("Default")} · v${bot.version}${bot.all_projects ? ` · ${t("All projects")}` : ""}`,
              status: t(
                bot.disabled
                  ? "Disabled"
                  : bot.archived
                    ? "Archived"
                    : "Enabled",
              ),
              icon: (
                <UserAvatar
                  person={{
                    id: bot.id,
                    nickname: bot.name,
                    assistant: true,
                    avatar: bot.avatar_config,
                  }}
                  size={32}
                />
              ),
            }))}
            onSelect={(id) => select(bots.find((bot) => bot.id === id) || null)}
          />
          <input
            ref={upload}
            className="settings-bot-upload"
            type="file"
            accept="application/json,.json"
            aria-label={t("Import assistant")}
            onChange={async (event) => {
              const file = event.target.files?.[0];
              event.target.value = "";
              if (!file) return;
              try {
                if (file.size > 2 * 1024 * 1024)
                  throw new Error(t("File is too large"));
                await save(JSON.parse(await file.text()), true);
              } catch (e) {
                setError(String(e));
              }
            }}
          />
        </>
      ) : (
        <form
          ref={form}
          className="settings-bot-editor"
          onSubmit={(event) => {
            event.preventDefault();
            if (!dirty || busy) return;
            const grant = form.current?.querySelector<HTMLButtonElement>(
              "[data-incomplete-grant] button",
            );
            if (grant) {
              grant.focus();
              setError(t("Select a person"));
              return;
            }
            void save(draft);
          }}
        >
          <SettingsBack
            label={t("Back to assistants")}
            onClick={() => {
              if (!busy) select(null);
            }}
          />
          <div className="settings-bot-heading">
            <UserAvatar
              person={{
                id: draft.id || "assistant",
                nickname: draft.name,
                assistant: true,
                avatar: draft.avatar_config,
              }}
              size={36}
            />
            <div>
              <h2>{draft.name || t("New assistant")}</h2>
              <p>{draft.id ? `v${draft.version}` : t("New assistant")}</p>
            </div>
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                select({
                  ...draft,
                  id: "",
                  version: 0,
                  owner_id: "server",
                  all_projects: false,
                  projects: [],
                  grants: [],
                  deleted: false,
                  name: draft.name + " (copy)",
                })
              }
            >
              <Copy size={14} />
              {t("Copy")}
            </button>
          </div>
          <fieldset className="settings-content" disabled={busy}>
            <Card title={t("Assistant")}>
              <TextField
                title={t("Nickname")}
                value={draft.name}
                required
                onChange={(name) => update({ name })}
              />
              <Row title={t("Avatar")}>
                <button type="button" onClick={() => setAvatarOpen(true)}>
                  <UserAvatar
                    person={{
                      id: draft.id || "assistant",
                      nickname: draft.name,
                      assistant: true,
                      avatar: draft.avatar_config,
                    }}
                    size={24}
                  />
                  {t("Choose your avatar")}
                </button>
              </Row>
              <TextField
                title={t("Description")}
                value={draft.description}
                onChange={(description) => update({ description })}
              />
            </Card>
            <Card title={t("System prompt")}>
              <Row
                title={t("System prompt")}
                help={t(
                  "Prompts are configuration, not secrets or permissions.",
                )}
                wide
              >
                <div className="settings-bot-prompt">
                  <textarea
                    aria-label={t("System prompt")}
                    rows={6}
                    value={draft.system_prompt || ""}
                    onChange={(event) =>
                      update({ system_prompt: event.target.value })
                    }
                  />
                  <details>
                    <summary>{t("Preview")}</summary>
                    <MarkdownMessage t={t}>
                      {draft.system_prompt || ""}
                    </MarkdownMessage>
                  </details>
                </div>
              </Row>
            </Card>
            <Card title={t("Execution")}>
              <Row title={t("Agent")}>
                <CustomSelect
                  label={t("Agent")}
                  value={draft.backend}
                  options={[
                    { value: "codex", label: "Codex" },
                    { value: "claude", label: "Claude Code" },
                  ]}
                  onChange={(backend) =>
                    update({
                      backend: backend as Bot["backend"],
                      model: "",
                      reasoning_effort: "",
                      permission_mode:
                        backend === "codex" ? "ask" : "acceptEdits",
                    })
                  }
                />
              </Row>
              <Row title={t("Model")}>
                <CustomSelect
                  label={t("Model")}
                  value={draft.model}
                  options={[
                    { value: "", label: t("Default") },
                    ...(agent?.catalog.models || []).map((m) => ({
                      value: m.model,
                      label: m.displayName,
                    })),
                    ...(draft.model &&
                    !agent?.catalog.models.some((m) => m.model === draft.model)
                      ? [{ value: draft.model, label: draft.model }]
                      : []),
                  ]}
                  onChange={(model) => update({ model, reasoning_effort: "" })}
                />
              </Row>
              <Row title={t("Reasoning effort")}>
                <CustomSelect
                  label={t("Reasoning effort")}
                  value={draft.reasoning_effort}
                  options={[
                    { value: "", label: t("Default") },
                    ...(model?.supportedReasoningEfforts || []).map((e) => ({
                      value: e.reasoningEffort,
                      label: effortLabel(e.reasoningEffort, t),
                    })),
                  ]}
                  onChange={(reasoning_effort) => update({ reasoning_effort })}
                />
              </Row>
              <Row title={t("Permissions")}>
                <CustomSelect
                  label={t("Permissions")}
                  value={draft.permission_mode}
                  options={(draft.backend === "codex"
                    ? ["ask", "auto", "fullAccess"]
                    : [
                        "manual",
                        "auto",
                        "acceptEdits",
                        "plan",
                        "dontAsk",
                        "bypassPermissions",
                      ]
                  ).map((value) => ({
                    value,
                    label: permissionLabel(draft.backend, value, t),
                  }))}
                  onChange={(permission_mode) => update({ permission_mode })}
                />
              </Row>
              <TextField
                title={t("Run time limit (seconds; 0 = unlimited)")}
                type="number"
                min={0}
                max={86400}
                value={draft.timeout_seconds || 0}
                onChange={(value) => update({ timeout_seconds: Number(value) })}
              />
            </Card>
            <Card title={t("Stages")}>
              {Object.entries(stages).map(([role, label]) => (
                <Row key={role} title={t(label)}>
                  <Toggle
                    label={t(label)}
                    value={draft.roles.includes(role)}
                    onChange={(checked) =>
                      update({
                        roles: checked
                          ? [...draft.roles, role]
                          : draft.roles.filter((r) => r !== role),
                      })
                    }
                  />
                </Row>
              ))}
            </Card>
            <Card title={t("Shared projects")}>
              <Row
                title={t("All projects")}
                help={t(
                  "Available to current and future projects. Project permissions still apply.",
                )}
              >
                <Toggle
                  label={t("All projects")}
                  value={draft.all_projects}
                  onChange={(all_projects) => update({ all_projects })}
                />
              </Row>
              {!draft.all_projects &&
                data.projects.map((project) => (
                  <Row key={project.id} title={project.name}>
                    <Toggle
                      label={project.name}
                      value={draft.projects.includes(project.id)}
                      onChange={(checked) =>
                        update({
                          projects: checked
                            ? [...draft.projects, project.id]
                            : draft.projects.filter((id) => id !== project.id),
                        })
                      }
                    />
                  </Row>
                ))}
              {!draft.all_projects && !data.projects.length && (
                <p className="settings-hint">{t("No projects")}</p>
              )}
            </Card>
            <Card title={t("Member permissions")}>
              {draft.grants?.map(
                (grant, index) =>
                  !grant.project_id && (
                    <div
                      className="settings-bot-grant"
                      data-incomplete-grant={!grant.user_id || undefined}
                      key={index}
                    >
                      <Row title={t("Member")}>
                        <CustomSelect
                          label={t("Member")}
                          value={grant.user_id || ""}
                          options={[
                            { value: "", label: t("Select a person") },
                            ...data.users
                              .filter(
                                (user) =>
                                  !user.disabled || user.id === grant.user_id,
                              )
                              .map((user) => ({
                                value: user.id,
                                label: userName(user),
                              })),
                          ]}
                          onChange={(user_id) =>
                            update({
                              grants: draft.grants?.map((g, i) =>
                                i === index ? { ...g, user_id } : g,
                              ),
                            })
                          }
                        />
                      </Row>
                      {Object.entries(rights).map(([right, label]) => (
                        <Row title={t(label)} key={right}>
                          <Toggle
                            label={t(label)}
                            value={!!grant[right as keyof typeof rights]}
                            onChange={(checked) =>
                              update({
                                grants: draft.grants?.map((g, i) =>
                                  i === index ? { ...g, [right]: checked } : g,
                                ),
                              })
                            }
                          />
                        </Row>
                      ))}
                      <div className="settings-card-actions">
                        <button
                          type="button"
                          className="settings-destructive"
                          onClick={() =>
                            update({
                              grants: draft.grants?.filter(
                                (_, i) => i !== index,
                              ),
                            })
                          }
                        >
                          {t("Remove")}
                        </button>
                      </div>
                    </div>
                  ),
              )}
              <div className="settings-card-actions">
                <button
                  type="button"
                  onClick={() =>
                    update({
                      grants: [
                        ...(draft.grants || []),
                        {
                          user_id: "",
                          use: true,
                          inspect_config: false,
                          maintain: false,
                          share: false,
                        },
                      ],
                    })
                  }
                >
                  <Plus size={14} />
                  {t("Add member permission")}
                </button>
              </div>
            </Card>
            <Card title={t("Status")}>
              <Row title={t("Disabled")}>
                <Toggle
                  label={t("Disabled")}
                  value={draft.disabled}
                  onChange={(disabled) => update({ disabled })}
                />
              </Row>
              <Row title={t("Archived")}>
                <Toggle
                  label={t("Archived")}
                  value={draft.archived}
                  onChange={(archived) => update({ archived })}
                />
              </Row>
              {draft.id && (
                <Row title={t("Delete")}>
                  <button
                    type="button"
                    className="settings-destructive"
                    onClick={() => setDeleteConfirm(true)}
                  >
                    {t("Delete")}
                  </button>
                </Row>
              )}
              {deleteConfirm && (
                <div className="settings-card-actions">
                  <span>{t("Delete assistant?")}</span>
                  <span className="settings-action-spacer" />
                  <button type="button" onClick={() => setDeleteConfirm(false)}>
                    {t("Cancel")}
                  </button>
                  <button
                    type="button"
                    className="settings-destructive"
                    onClick={() => void save({ ...draft, deleted: true })}
                  >
                    {t("Delete")}
                  </button>
                </div>
              )}
            </Card>
            {draft.id && (
              <Card title={t("Version history")}>
                <Row title={t("Version history")}>
                  <button
                    type="button"
                    aria-expanded={historyOpen}
                    onClick={() => setHistoryOpen((value) => !value)}
                  >
                    {t(historyOpen ? "Hide" : "Show")}
                  </button>
                </Row>
                {historyOpen && (
                  <div className="settings-bot-history">
                    {historyLoading ? (
                      <p className="settings-hint" role="status">
                        {t("Working…")}
                      </p>
                    ) : (
                      versions.map((version) => (
                        <details key={version.version}>
                          <summary>
                            v{version.version} · {version.name}
                          </summary>
                          <p>
                            {t("Actor")}: {version.updated_by} ·{" "}
                            {version.updated_at
                              ? new Date(version.updated_at).toLocaleString()
                              : ""}
                          </p>
                          <p>
                            {version.backend} · {version.model || t("Default")}{" "}
                            ·{" "}
                            {permissionLabel(
                              version.backend,
                              version.permission_mode,
                              t,
                            )}
                          </p>
                          <MarkdownMessage t={t}>
                            {version.system_prompt || ""}
                          </MarkdownMessage>
                        </details>
                      ))
                    )}
                  </div>
                )}
                <div className="settings-card-actions">
                  <button type="button" onClick={() => exportBot(false)}>
                    <Download size={14} />
                    {t("Export description")}
                  </button>
                  <button type="button" onClick={() => exportBot(true)}>
                    <Download size={14} />
                    {t("Export configuration")}
                  </button>
                </div>
              </Card>
            )}
            <button type="submit" hidden />
          </fieldset>
        </form>
      )}
      {avatarOpen &&
        draft &&
        createPortal(
          <AvatarDialog
            user={{
              id: draft.id || "assistant",
              nickname: draft.name,
              assistant: true,
              avatar: draft.avatar_config,
            }}
            t={t}
            onClose={() => setAvatarOpen(false)}
            onSave={async (avatar_config) => update({ avatar_config })}
          />,
          document.body,
        )}
    </div>
  );
}
