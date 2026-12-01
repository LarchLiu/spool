import { Avatar, Style } from "@dicebear/core";
import clay from "@dicebear/styles/clay.json" with { type: "json" };
import pixelArt from "@dicebear/styles/pixel-art.json" with { type: "json" };
import croodles from "@dicebear/styles/croodles.json" with { type: "json" };
import lorelei from "@dicebear/styles/lorelei.json" with { type: "json" };
import notionists from "@dicebear/styles/notionists.json" with { type: "json" };
import toonHead from "@dicebear/styles/toon-head.json" with { type: "json" };
import voxelArt from "@dicebear/styles/voxel-art.json" with { type: "json" };
import thumbs from "@dicebear/styles/thumbs.json" with { type: "json" };
import bottts from "@dicebear/styles/bottts.json" with { type: "json" };
import botttsNeutral from "@dicebear/styles/bottts-neutral.json" with { type: "json" };
import pixelbot from "@dicebear/styles/pixelbot.json" with { type: "json" };
import voxelBot from "@dicebear/styles/voxel-bot.json" with { type: "json" };
import { avatarMetadata } from "./avatar-meta.js";
import type { NamedPerson } from "./user-name";

export const avatarStyles = [
  ["clay", "Clay"],
  ["pixel-art", "Pixel Art"],
  ["croodles", "Croodles"],
  ["lorelei", "Lorelei"],
  ["notionists", "Notionists"],
  ["toon-head", "Toon Head"],
  ["voxel-art", "Voxel Art"],
  ["thumbs", "Thumbs"],
] as const;
export const botAvatarStyles = [
  ["bottts", "Bottts"],
  ["bottts-neutral", "Bottts Neutral"],
  ["pixelbot", "Pixelbot"],
  ["voxel-bot", "Voxel Bot"],
] as const;
export type AvatarStyle =
  (typeof avatarStyles)[number][0] | (typeof botAvatarStyles)[number][0];
export type AvatarConfig = { style: AvatarStyle; seed: string };
export type AvatarIdentity = NamedPerson & {
  bot?: boolean;
  assistant?: boolean;
  avatar?: AvatarConfig;
};
export const defaultAvatar: AvatarConfig = {
  style: "clay",
  seed: "",
};

const definitions = {
  clay,
  "pixel-art": pixelArt,
  croodles,
  lorelei,
  notionists,
  "toon-head": toonHead,
  "voxel-art": voxelArt,
  thumbs,
  bottts,
  "bottts-neutral": botttsNeutral,
  pixelbot,
  "voxel-bot": voxelBot,
};
const styles: Partial<Record<AvatarStyle, Style>> = {};
const avatarCache = new Map<string, string>();
let avatarCacheBytes = 0;
const avatarCacheLimit = 256;
const avatarCacheByteLimit = 8 * 1024 * 1024;

export function avatarAttribution(style: AvatarStyle) {
  return avatarMetadata[style];
}

export function avatarName(person: AvatarIdentity): string {
  return person.nickname.trim() || person.username?.trim() || person.id;
}

export function usesBotAvatar(person: AvatarIdentity): boolean {
  return !!(person.assistant || person.bot || person.id === "spool-bot");
}

export function avatarConfig(person: AvatarIdentity): AvatarConfig {
  const config = person.avatar;
  const assistant = usesBotAvatar(person);
  const choices: readonly (readonly [AvatarStyle, string])[] = assistant
    ? botAvatarStyles
    : avatarStyles;
  if (config && choices.some(([style]) => style === config.style))
    return config;
  if (assistant) return { style: "bottts", seed: "" };
  // Also handle an older server response until its database has been upgraded.
  if (config && ["bottts-neutral", "shapes", "initials"].includes(config.style))
    return { style: defaultAvatar.style, seed: config.seed };
  return defaultAvatar;
}

export function avatarChoices(name: string, page: number): string[] {
  // Bound by Unicode code points so even four-byte characters fit the API limit.
  const prefix =
    [...name.replace(/\p{Cc}/gu, "")].slice(0, 24).join("") || "spool";
  return Array.from(
    { length: 12 },
    (_, index) => `${prefix}:${page * 12 + index + 1}`,
  );
}

export function avatarDataURI(person: AvatarIdentity): string {
  const config = avatarConfig(person);
  const seed = config.seed || avatarName(person);
  const key = JSON.stringify([config.style, seed]);
  const cached = avatarCache.get(key);
  if (cached !== undefined) {
    avatarCache.delete(key);
    avatarCache.set(key, cached);
    return cached;
  }
  const style = (styles[config.style] ??= new Style(definitions[config.style]));
  const uri = new Avatar(style, {
    seed,
    size: 96,
    backgroundColor: ["dbe8d2", "f2d5c8", "e8dfb4", "cce2e5", "d8dded"],
  }).toDataUri();
  // One local image per resolved identity, shared across components and sizes.
  avatarCache.set(key, uri);
  avatarCacheBytes += uri.length;
  while (
    avatarCache.size > avatarCacheLimit ||
    avatarCacheBytes > avatarCacheByteLimit
  ) {
    const oldest = avatarCache.keys().next().value;
    if (oldest === undefined) break;
    avatarCacheBytes -= avatarCache.get(oldest)!.length;
    avatarCache.delete(oldest);
  }
  return uri;
}
