import { useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import type { Translator } from "./i18n";
import type {
  LibraryCredentialPatch,
  LibraryDetail,
  LibraryMCP,
} from "./settings-client";
import { CustomSelect } from "./custom-select";
import { Hint, PathField, Row, SettingsError } from "./settings-ui";

type CredentialAction = "keep" | "set" | "empty" | "delete";
export type CredentialRow = {
  id: string;
  key: string;
  value: string;
  saved: boolean;
  action: CredentialAction;
};
export type CredentialDraft = {
  mode: "patch" | "replace";
  savedKeys: string[];
  rows: CredentialRow[];
};
export type MCPDraft = {
  transport: LibraryMCP["transport"];
  baselineTransport: LibraryMCP["transport"];
  existing: boolean;
  dirty: boolean;
  stdio: { command: string; args: string[]; env: CredentialDraft };
  http: {
    url: string;
    headers: CredentialDraft;
    token: string;
    tokenAction: "keep" | "set" | "delete";
    tokenUndo?: {
      token: string;
      action: "keep" | "set" | "delete";
      authorization: CredentialRow[];
      mode: CredentialDraft["mode"];
    };
  };
};

function credentialDraft(
  keys: string[],
  values?: Record<string, string>,
): CredentialDraft {
  return {
    mode: values === undefined ? "patch" : "replace",
    savedKeys: [...keys],
    rows:
      values === undefined
        ? keys.map((key) => ({
            id: `saved:${key}`,
            key,
            value: "",
            saved: true,
            action: "keep",
          }))
        : Object.entries(values).map(([key, value]) => ({
            id: crypto.randomUUID(),
            key,
            value,
            saved: false,
            action: value === "" ? "empty" : "set",
          })),
  };
}

export function newCredentialRow(): CredentialRow {
  return {
    id: crypto.randomUUID(),
    key: "",
    value: "",
    saved: false,
    action: "set",
  };
}

export function libraryMCPDraft(entry: LibraryDetail): MCPDraft {
  const config = entry.mcp ?? { transport: "stdio" };
  return {
    transport: config.transport,
    baselineTransport: config.transport,
    existing: !!entry.id,
    dirty: false,
    stdio: {
      command: config.command ?? "",
      args: [...(config.args ?? [])],
      env: credentialDraft(entry.env_keys ?? [], config.env),
    },
    http: {
      url: config.url ?? "",
      headers: credentialDraft(entry.header_keys ?? [], config.headers),
      token: "",
      tokenAction: "keep",
    },
  };
}

export function parseMCPJSON(text: string): LibraryMCP {
  const config = JSON.parse(text) as LibraryMCP;
  if (
    !config ||
    typeof config !== "object" ||
    Array.isArray(config) ||
    !["stdio", "http", "sse"].includes(config.transport)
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
  if (
    (config.transport === "stdio" &&
      (config.url || Object.keys(config.headers ?? {}).length)) ||
    (config.transport !== "stdio" &&
      (config.command ||
        config.args?.length ||
        Object.keys(config.env ?? {}).length))
  )
    throw new Error("Invalid MCP configuration.");
  return config;
}

// JSON 只在明确应用时替换当前配置；省略凭据恢复为保持已保存值。
export function applyMCPJSON(draft: MCPDraft, text: string): MCPDraft {
  const config = parseMCPJSON(text);
  const next = structuredClone(draft);
  next.transport = config.transport;
  next.dirty = true;
  if (config.transport === "stdio") {
    next.stdio.command = config.command ?? "";
    next.stdio.args = [...(config.args ?? [])];
    next.stdio.env = credentialDraft(draft.stdio.env.savedKeys, config.env);
    if (config.headers !== undefined)
      next.http.headers = credentialDraft(
        draft.http.headers.savedKeys,
        config.headers,
      );
  } else {
    next.http.url = config.url ?? "";
    next.http.headers = credentialDraft(
      draft.http.headers.savedKeys,
      config.headers,
    );
    next.http.token = "";
    next.http.tokenAction = "keep";
    next.http.tokenUndo = undefined;
    const bearer = next.http.headers.rows.find(
      (row) =>
        row.key.toLowerCase() === "authorization" &&
        /^Bearer\s+/i.test(row.value),
    );
    if (bearer) {
      next.http.token = bearer.value.replace(/^Bearer\s+/i, "");
      next.http.tokenAction = "set";
      next.http.headers.rows = next.http.headers.rows.filter(
        (row) => row !== bearer,
      );
    }
    if (config.env !== undefined)
      next.stdio.env = credentialDraft(draft.stdio.env.savedKeys, config.env);
  }
  return next;
}

export function setBearerToken(draft: MCPDraft, value: string): MCPDraft {
  let headers = draft.http.headers;
  if (headers.mode === "replace") {
    const rows = headers.rows.filter(
      (row) =>
        !(
          value !== "" &&
          row.saved &&
          row.action === "keep" &&
          row.key.toLowerCase() === "authorization"
        ),
    );
    const savedKey = headers.savedKeys.find(
      (key) => key.toLowerCase() === "authorization",
    );
    // 留空覆盖 JSON 导入的 Token，但不能用完整 map 丢掉已保存的隐藏值。
    if (
      value === "" &&
      savedKey &&
      !rows.some((row) => row.key.toLowerCase() === "authorization")
    )
      rows.push(...credentialDraft([savedKey]).rows);
    headers = { ...headers, rows };
  }
  return {
    ...draft,
    dirty: true,
    http: {
      ...draft.http,
      headers,
      token: value,
      tokenAction: value === "" ? "keep" : "set",
      tokenUndo: undefined,
    },
  };
}

export function clearBearerToken(draft: MCPDraft): MCPDraft {
  const headers = {
    ...draft.http.headers,
    rows: draft.http.headers.rows.flatMap((row) => {
      if (row.key.toLowerCase() !== "authorization") return [row];
      return draft.http.headers.mode === "replace"
        ? []
        : [{ ...row, value: "", action: "keep" as const }];
    }),
  };
  const tokenUndo = {
    token: draft.http.token,
    action: draft.http.tokenAction,
    authorization: draft.http.headers.rows.filter(
      (row) => row.key.toLowerCase() === "authorization",
    ),
    mode: draft.http.headers.mode,
  };
  return {
    ...draft,
    dirty: true,
    http: {
      ...draft.http,
      headers,
      token: "",
      tokenAction: "delete",
      tokenUndo,
    },
  };
}

export function undoBearerToken(draft: MCPDraft): MCPDraft {
  const previous = draft.http.tokenUndo;
  if (!previous) return setBearerToken(draft, "");
  const headers =
    previous.mode === draft.http.headers.mode
      ? {
          ...draft.http.headers,
          rows: [
            ...draft.http.headers.rows.filter(
              (row) => row.key.toLowerCase() !== "authorization",
            ),
            ...previous.authorization,
          ],
        }
      : draft.http.headers;
  return {
    ...draft,
    dirty: true,
    http: {
      ...draft.http,
      headers,
      token: previous.token,
      tokenAction: previous.action,
      tokenUndo: undefined,
    },
  };
}

function credentialSave(draft: CredentialDraft, kind: "env" | "headers") {
  const values: Record<string, string> = Object.create(null);
  const patch: Record<string, string | null> = Object.create(null);
  const seen = new Set<string>();
  const usePatch =
    draft.mode === "patch" ||
    draft.rows.some((row) => row.saved && row.action === "keep");
  for (const row of draft.rows) {
    const key = row.key;
    const canonical = kind === "headers" ? key.toLowerCase() : key;
    const valid =
      kind === "env"
        ? /^[A-Za-z_][A-Za-z0-9_]*$/.test(key)
        : /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(key);
    if (!valid || seen.has(canonical))
      throw new Error("Credential names must be valid and unique.");
    seen.add(canonical);
    if (row.action === "keep") continue;
    if (row.action === "delete") {
      if (usePatch) patch[key] = null;
    } else {
      if (row.action === "set" && row.value === "")
        throw new Error("Enter a value or explicitly choose an empty value.");
      const value = row.action === "empty" ? "" : row.value;
      if (usePatch) patch[key] = value;
      else values[key] = value;
    }
  }
  // 保持隐藏凭据时，完整替换改用 patch：移除省略的旧键，不回传任何旧值。
  if (draft.mode === "replace" && usePatch)
    for (const key of draft.savedKeys) {
      const canonical = kind === "headers" ? key.toLowerCase() : key;
      if (!seen.has(canonical)) patch[key] = null;
    }
  return {
    values: usePatch ? undefined : { ...values },
    patch: Object.keys(patch).length ? { ...patch } : undefined,
  };
}

export function saveMCPDraft(draft: MCPDraft): {
  mcp: LibraryMCP;
  credentials?: LibraryCredentialPatch;
} {
  const changedTransport =
    draft.existing && draft.transport !== draft.baselineTransport;
  const credentials: LibraryCredentialPatch = {};
  let mcp: LibraryMCP;
  if (draft.transport === "stdio") {
    const env = credentialSave(draft.stdio.env, "env");
    mcp = {
      transport: "stdio",
      command: draft.stdio.command,
      args: [...draft.stdio.args],
      ...(env.values !== undefined ? { env: env.values } : {}),
    };
    if (env.patch) credentials.env = env.patch;
    if (
      changedTransport ||
      (draft.http.headers.mode === "replace" &&
        draft.http.headers.rows.length === 0)
    )
      mcp.headers = {};
  } else {
    const headers = credentialSave(draft.http.headers, "headers");
    if (draft.http.tokenAction !== "keep") {
      if (
        draft.http.headers.rows.some(
          (row) =>
            row.key.toLowerCase() === "authorization" && row.action !== "keep",
        )
      )
        throw new Error(
          "Edit either the Bearer token or the Authorization header, not both.",
        );
      const token = draft.http.token
        .trim()
        .replace(/^Bearer(?:\s+|$)/i, "")
        .trim();
      if (draft.http.tokenAction === "set" && !token)
        throw new Error("Enter a Bearer token.");
      if (headers.values !== undefined) {
        if (draft.http.tokenAction === "delete")
          delete headers.values.Authorization;
        else headers.values.Authorization = `Bearer ${token}`;
      } else {
        headers.patch ??= {};
        headers.patch.Authorization =
          draft.http.tokenAction === "delete" ? null : `Bearer ${token}`;
      }
    }
    mcp = {
      transport: draft.transport,
      url: draft.http.url,
      ...(headers.values !== undefined ? { headers: headers.values } : {}),
    };
    if (headers.patch) credentials.headers = headers.patch;
    if (
      changedTransport ||
      (draft.stdio.env.mode === "replace" && draft.stdio.env.rows.length === 0)
    )
      mcp.env = {};
  }
  return { mcp, ...(Object.keys(credentials).length ? { credentials } : {}) };
}

function CredentialFields({
  draft,
  kind,
  onChange,
  t,
}: {
  draft: CredentialDraft;
  kind: "env" | "headers";
  onChange: (draft: CredentialDraft) => void;
  t: Translator;
}) {
  const header = kind === "headers";
  const update = (id: string, changes: Partial<CredentialRow>) =>
    onChange({
      ...draft,
      rows: draft.rows.map((row) =>
        row.id === id ? { ...row, ...changes } : row,
      ),
    });
  return (
    <Row
      title={t(header ? "Custom request headers" : "Environment variables")}
      wide
    >
      <div className="settings-mcp-list">
        {draft.mode === "replace" && (
          <Hint>{t("This replaces all saved values in this group.")}</Hint>
        )}
        {draft.rows.map((row, index) => (
          <div key={row.id} className="settings-mcp-row">
            <input
              aria-label={t(
                header ? "Header name {index}" : "Environment name {index}",
                { index: index + 1 },
              )}
              placeholder={t(header ? "Header name" : "Environment name")}
              value={row.key}
              readOnly={row.saved}
              disabled={row.action === "delete"}
              required
              autoComplete="off"
              spellCheck={false}
              onChange={(event) => update(row.id, { key: event.target.value })}
            />
            <input
              aria-label={t(
                header ? "Header value {index}" : "Environment value {index}",
                { index: index + 1 },
              )}
              type="password"
              value={row.value}
              placeholder={
                row.saved ? t("Saved; leave blank to keep") : t("Value")
              }
              disabled={row.action === "delete" || row.action === "empty"}
              required={!row.saved}
              autoComplete="off"
              spellCheck={false}
              onChange={(event) =>
                update(row.id, {
                  value: event.target.value,
                  action:
                    event.target.value === "" && row.saved ? "keep" : "set",
                })
              }
            />
            <button
              type="button"
              aria-pressed={row.action === "empty"}
              disabled={row.action === "delete"}
              onClick={() =>
                update(row.id, {
                  value: "",
                  action:
                    row.action === "empty"
                      ? row.saved
                        ? "keep"
                        : "set"
                      : "empty",
                })
              }
            >
              {t("Empty value")}
            </button>
            <button
              type="button"
              aria-label={t("Remove credential {name}", {
                name: row.key || index + 1,
              })}
              onClick={() =>
                row.saved
                  ? update(row.id, {
                      action: row.action === "delete" ? "keep" : "delete",
                      value: "",
                    })
                  : onChange({
                      ...draft,
                      rows: draft.rows.filter((item) => item.id !== row.id),
                    })
              }
            >
              {row.action === "delete" ? t("Undo") : <Trash2 size={15} />}
            </button>
          </div>
        ))}
        <div className="settings-mcp-inline">
          <button
            type="button"
            onClick={() =>
              onChange({ ...draft, rows: [...draft.rows, newCredentialRow()] })
            }
          >
            <Plus size={15} />
            {t(header ? "Add request header" : "Add environment variable")}
          </button>
          {!!(draft.rows.length || draft.savedKeys.length) && (
            <button
              type="button"
              onClick={() => onChange({ ...draft, mode: "replace", rows: [] })}
            >
              {t("Clear all saved values in this group")}
            </button>
          )}
        </div>
      </div>
    </Row>
  );
}

export function MCPForm({
  draft,
  json,
  onChange,
  t,
}: {
  draft: MCPDraft;
  json: string;
  onChange: (draft: MCPDraft, json: string) => void;
  t: Translator;
}) {
  const [error, setError] = useState("");
  const [confirm, setConfirm] = useState(false);
  const change = (next: MCPDraft) => onChange({ ...next, dirty: true }, json);
  const apply = (confirmed = false) => {
    try {
      const config = parseMCPJSON(json);
      const replacesSaved =
        (config.env !== undefined && draft.stdio.env.savedKeys.length > 0) ||
        (config.headers !== undefined &&
          draft.http.headers.savedKeys.length > 0);
      if (!confirmed && (draft.dirty || replacesSaved)) {
        setConfirm(true);
        setError("");
        return;
      }
      onChange(applyMCPJSON(draft, json), "");
      setConfirm(false);
      setError("");
    } catch (cause) {
      setConfirm(false);
      setError(
        cause instanceof SyntaxError
          ? "Invalid MCP configuration."
          : String(cause instanceof Error ? cause.message : cause),
      );
    }
  };
  const hasAuthorization =
    draft.http.headers.rows.some(
      (row) => row.key.toLowerCase() === "authorization",
    ) ||
    draft.http.headers.savedKeys.some(
      (key) => key.toLowerCase() === "authorization",
    );
  return (
    <>
      <Row title={t("MCP transport")}>
        <CustomSelect
          menuClassName="settings-select-menu"
          label={t("MCP transport")}
          value={draft.transport}
          options={[
            { value: "stdio", label: t("Local command (stdio)") },
            { value: "http", label: t("Service address (HTTP)") },
            { value: "sse", label: t("Service address (SSE)") },
          ]}
          onChange={(value) => {
            change({ ...draft, transport: value as MCPDraft["transport"] });
          }}
        />
      </Row>
      {draft.existing && draft.transport !== draft.baselineTransport && (
        <Row title={t("Transport change")} wide>
          <Hint>
            {t(
              "Saving this transport removes the previous transport's connection settings and credentials. Switching back before saving restores your draft.",
            )}
          </Hint>
        </Row>
      )}
      {draft.transport === "stdio" ? (
        <>
          <PathField
            title={t("MCP command")}
            kind="executable"
            value={draft.stdio.command}
            onChange={(command) =>
              change({ ...draft, stdio: { ...draft.stdio, command } })
            }
            t={t}
          />
          <Row title={t("Arguments")} wide>
            <div className="settings-mcp-list">
              <Hint>
                {t(
                  "Each item is one argument, including spaces or an empty value. No shell splitting.",
                )}
              </Hint>
              {draft.stdio.args.map((argument, index) => (
                <div className="settings-mcp-row" key={index}>
                  <input
                    aria-label={t("Argument {index}", { index: index + 1 })}
                    value={argument}
                    autoComplete="off"
                    spellCheck={false}
                    onChange={(event) =>
                      change({
                        ...draft,
                        stdio: {
                          ...draft.stdio,
                          args: draft.stdio.args.map((value, at) =>
                            at === index ? event.target.value : value,
                          ),
                        },
                      })
                    }
                  />
                  <button
                    type="button"
                    aria-label={t("Remove argument {index}", {
                      index: index + 1,
                    })}
                    onClick={() =>
                      change({
                        ...draft,
                        stdio: {
                          ...draft.stdio,
                          args: draft.stdio.args.filter(
                            (_, at) => at !== index,
                          ),
                        },
                      })
                    }
                  >
                    <Trash2 size={15} />
                  </button>
                </div>
              ))}
              <div>
                <button
                  type="button"
                  onClick={() =>
                    change({
                      ...draft,
                      stdio: {
                        ...draft.stdio,
                        args: [...draft.stdio.args, ""],
                      },
                    })
                  }
                >
                  <Plus size={15} />
                  {t("Add argument")}
                </button>
              </div>
            </div>
          </Row>
          <CredentialFields
            draft={draft.stdio.env}
            kind="env"
            t={t}
            onChange={(env) =>
              change({ ...draft, stdio: { ...draft.stdio, env } })
            }
          />
        </>
      ) : (
        <>
          <Row title={t("MCP service address")} wide>
            <div className="settings-mcp-inline">
              <input
                aria-label={t("MCP service address")}
                type="url"
                required
                value={draft.http.url}
                placeholder="https://example.com/mcp"
                autoComplete="off"
                spellCheck={false}
                onChange={(event) =>
                  change({
                    ...draft,
                    http: { ...draft.http, url: event.target.value },
                  })
                }
              />
            </div>
          </Row>
          <Row
            title={t("Bearer Token")}
            help={t(
              "Enter only the token. Leave blank to keep the saved authorization.",
            )}
            wide
          >
            <div className="settings-mcp-inline">
              <input
                aria-label={t("Bearer Token")}
                type="password"
                value={draft.http.token}
                placeholder={
                  hasAuthorization
                    ? t("Saved; leave blank to keep")
                    : t("Optional")
                }
                autoComplete="off"
                spellCheck={false}
                onChange={(event) =>
                  change(setBearerToken(draft, event.target.value))
                }
              />
              {(hasAuthorization || draft.http.tokenAction !== "keep") && (
                <button
                  type="button"
                  onClick={() =>
                    change(
                      draft.http.tokenAction === "delete"
                        ? undoBearerToken(draft)
                        : clearBearerToken(draft),
                    )
                  }
                >
                  {t(
                    draft.http.tokenAction === "delete"
                      ? "Undo"
                      : "Clear saved Token",
                  )}
                </button>
              )}
              {draft.http.tokenAction === "delete" && (
                <span>{t("Token will be removed when saved.")}</span>
              )}
            </div>
          </Row>
          <CredentialFields
            draft={draft.http.headers}
            kind="headers"
            t={t}
            onChange={(headers) =>
              change({ ...draft, http: { ...draft.http, headers } })
            }
          />
        </>
      )}
      <Row title={t("Advanced configuration")} wide>
        <details className="settings-mcp-json">
          <summary>{t("Import MCP JSON (advanced)")}</summary>
          <Hint>
            {t(
              "Applying JSON replaces your MCP draft. Omitted credentials keep saved values; provided maps replace the whole group. JSON is not required for the form.",
            )}
          </Hint>
          <textarea
            aria-label={t("MCP configuration (JSON)")}
            value={json}
            rows={8}
            autoComplete="off"
            spellCheck={false}
            onChange={(event) => {
              setConfirm(false);
              setError("");
              onChange(draft, event.target.value);
            }}
          />
          <SettingsError message={error} t={t} />
          {confirm && (
            <Hint>
              {t(
                "Apply JSON and replace unsaved MCP changes or saved credential groups?",
              )}
            </Hint>
          )}
          <div className="settings-mcp-inline">
            <button
              type="button"
              disabled={!json.trim()}
              onClick={() => apply(confirm)}
            >
              {t(confirm ? "Confirm JSON replacement" : "Apply JSON to form")}
            </button>
            {!!json && (
              <button
                type="button"
                onClick={() => {
                  setConfirm(false);
                  setError("");
                  onChange(draft, "");
                }}
              >
                {t("Discard JSON")}
              </button>
            )}
            {confirm && (
              <button type="button" onClick={() => setConfirm(false)}>
                {t("Cancel")}
              </button>
            )}
          </div>
        </details>
      </Row>
    </>
  );
}
