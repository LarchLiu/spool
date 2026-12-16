import Codex from "@lobehub/icons/es/Codex/components/Mono.js";
import Claude from "@lobehub/icons/es/Claude/components/Mono.js";
import CodexColor from "@lobehub/icons/es/Codex/components/Inner.js";
import ClaudeColor from "@lobehub/icons/es/Claude/components/Color.js";
import Antigravity from "@lobehub/icons/es/Antigravity/components/Mono.js";
import AntigravityColor from "@lobehub/icons/es/Antigravity/components/Color.js";
import DeepSeek from "@lobehub/icons/es/DeepSeek/components/Mono.js";
import DeepSeekColor from "@lobehub/icons/es/DeepSeek/components/Color.js";
import { Bot } from "lucide-react";
import { agentName } from "./agent-presentation";
import type { Backend } from "./types";

export function AgentIcon({ backend, size = 14, decorative = false, colored = false }: {
  backend: Backend; size?: number; decorative?: boolean; colored?: boolean;
}) {
  const Icon = backend === "claude" ? colored ? ClaudeColor : Claude
    : backend === "codex" ? colored ? CodexColor : Codex
    : backend === "deepseek-harness" ? colored ? DeepSeekColor : DeepSeek
    : backend === "acp:antigravity" ? colored ? AntigravityColor : Antigravity : Bot;
  return <Icon className="agent-icon" size={size} role={decorative ? undefined : "img"}
    aria-label={decorative ? undefined : agentName(backend)} aria-hidden={decorative || undefined} focusable="false" />;
}
