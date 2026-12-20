export type GoalCommand = {
  action: "get" | "clear" | "set";
  objective?: string;
};

export function parseGoalCommand(message: string): GoalCommand | null {
  const match = /^\/goal(?:\s+([\s\S]*))?$/.exec(message.trim());
  if (!match) return null;
  const argument = (match[1] || "").trim();
  if (!argument) return { action: "get" };
  if (["clear", "stop", "off", "reset", "none", "cancel"].includes(argument))
    return { action: "clear" };
  return { action: "set", objective: argument };
}

export function goalSuggestion(message: string): boolean {
  return /^\/(?:g(?:o(?:a(?:l)?)?)?)?$/.test(message);
}
import type { AgentCommand } from "./types";

export const wikiCommand: AgentCommand = {
  name: "wiki",
  displayName: "Wiki",
  description: "Create, maintain and ask about this project's Wiki",
  builtin: true,
  kind: "prompt",
};

export const wikiActions: AgentCommand[] = [
  {
    name: "wiki create",
    displayName: "Create Wiki",
    description:
      "Analyze this project for the first time and generate documents and a graph",
  },
  {
    name: "wiki update",
    displayName: "Update Wiki",
    description:
      "Compare source changes, update affected content and validate again",
  },
  {
    name: "wiki revise",
    displayName: "Revise Wiki",
    description:
      "Revision results and summaries are visible to project members",
  },
  {
    name: "wiki regenerate",
    displayName: "Regenerate Wiki",
    description: "Analyze the entire current scope again",
  },
  {
    name: "wiki ask",
    displayName: "Ask Wiki",
    description:
      "Read the documents and check source code when needed to answer",
  },
  {
    name: "wiki assess",
    displayName: "Assess changes",
    description:
      "Analyze the features, flows, states and clients affected by a requirement",
  },
].map((command) => ({ ...command, builtin: true, kind: "prompt" }));

export function wikiSubmenu(message: string) {
  return /^\/wiki\s+[^\s]*$/i.test(message);
}

export function wikiCommandError(message: string) {
  const command = parseSlashCommand(message);
  if (command?.name.toLowerCase() !== "wiki") return null;
  const [action, ...rest] = command.arguments.split(/\s+/);
  if (!wikiActions.some((item) => item.name === `wiki ${action}`))
    return "Choose a Wiki action" as const;
  if (!rest.join(" ").trim()) {
    if (action === "revise") return "Describe how to revise the Wiki" as const;
    if (action === "ask") return "Enter a question for Wiki" as const;
    if (action === "assess") return "Describe the change to assess" as const;
  }
  return null;
}

export function parseSlashCommand(message: string) {
  const match = /^\/([^\s/\\`"]+)(?:\s+([\s\S]*))?$/.exec(message.trim());
  return match ? { name: match[1], arguments: (match[2] || "").trim() } : null;
}

export function findSlashCommand(commands: AgentCommand[], name: string) {
  if (name.toLowerCase() === "wiki") name = "wiki";
  return (
    commands.find((command) => command.name === name) ||
    commands.find((command) => command.aliases?.includes(name))
  );
}

/** 开头的 `/ ` 是临时命令前缀，后缀保留为原草稿，不参与菜单筛选。 */
export function slashCommandDraft(message: string) {
  return message.startsWith("/ ") ? message.slice(2) : undefined;
}

export function completeSlashCommand(message: string, name: string) {
  return `/${name} ${slashCommandDraft(message) ?? ""}`;
}

/** 原生 slash 不能插入当前回合；普通文本、附件和 Thread 上下文仍可 steer。 */
export function canSteerMessage(message: string) {
  return parseSlashCommand(message) === null && !message.trimStart().startsWith("/library:");
}

export function commandSuggestions(message: string, commands: AgentCommand[], nativeControls = false) {
  if (slashCommandDraft(message) !== undefined) message = "/";
  if (
    commands.some((command) => command.name === "wiki" && (!nativeControls || command.builtin === true && command.kind === "prompt")) &&
    wikiSubmenu(message)
  ) {
    const query = message.trim().slice(5).trim().toLowerCase();
    return wikiActions.filter((command) =>
      `${command.name.slice(5)} ${command.displayName} ${command.description}`
        .toLowerCase()
        .includes(query),
    );
  }
  const match = /^\/([^\s/\\]*)$/.exec(message);
  if (!match) return null;
  const query = match[1].toLowerCase();
  const rank = (command: AgentCommand) =>
    command.name.startsWith(query)
      ? 0
      : command.aliases?.some((alias) => alias.startsWith(query))
        ? 1
        : 2;
  return commands
    .filter((command) =>
      [
        command.name,
        command.displayName || "",
        ...(command.aliases || []),
        command.description,
      ].some((value) => value.toLowerCase().includes(query)),
    )
    .sort(
      (a, b) =>
        Number(a.kind === "skill") - Number(b.kind === "skill") ||
        rank(a) - rank(b) ||
        (a.displayName || a.name).localeCompare(b.displayName || b.name) ||
        a.name.localeCompare(b.name),
    );
}
