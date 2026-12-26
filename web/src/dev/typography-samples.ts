import fixtures from "../../../ui/typography-fixtures.json";
import type { Locale } from "../preferences";

import {
  textSizes,
  fontSizeTiers,
  typographyRoles,
  typographyTokens,
  type TextSize,
} from "../generated/typography";

export { fixtures };
export type PreviewMode = TextSize;
export type PreviewConfiguration = "baseline" | "candidate";

// 预览只派生展示顺序，不再维护第二份字阶或角色定义。
export const tiers = fontSizeTiers;
export const candidateSizes = Object.fromEntries<readonly number[]>(
  textSizes.map((mode) => [
    mode,
    tiers.map((tier) => typographyTokens.fontSizes[tier][mode]),
  ]),
) as Record<TextSize, readonly number[]>;
export const previewRoles = typographyRoles.map(
  (role) => [role, typographyTokens.roles[role].size] as const,
);

export function previewMarkdown(locale: Locale) {
  const sample = fixtures.samples[locale];
  return [
    ...Array.from(
      { length: 6 },
      (_, index) =>
        `${"#".repeat(index + 1)} ${sample.heading} · H${index + 1}\n\n${sample.paragraph}`,
    ),
    `**${sample.heading}** · I/l/1 · 0123456789 · \`src/components/LongUnbrokenComponentName.tsx\``,
    `> ${sample.quote}\n>\n> - ${sample.paragraph}\n>   - ${sample.quote}`,
    `1. ${sample.heading}\n   - ${sample.paragraph}\n     - ${sample.quote}\n2. **${sample.task}**`,
    "| 0123456789 | I/l/1 | src/components/LongUnbrokenComponentName.tsx | 中文・日本語・English |\n| --- | --- | --- | --- |\n" +
      `| 0001 | I/l/1 | src/components/LongUnbrokenComponentName.tsx | ${sample.paragraph} |`,
    '```typescript\nconst label = "中文・日本語・English · I/l/1";\nconst path = "src/components/LongUnbrokenComponentName.tsx";\nconsole.log(label, path);\n```',
    `> ${sample.secondary}`,
  ].join("\n\n");
}

export function previewIntelligentUI(locale: Locale) {
  const sample = fixtures.samples[locale];
  return `export default function App() {
  const [note, setNote] = useValue("note", ${JSON.stringify(sample.note)});
  const [count, setCount] = useValue("count", 0);
  const [mode, setMode] = useValue("mode", "normal");
  return <Card title=${JSON.stringify(sample.heading)} subtitle=${JSON.stringify(sample.secondary)}>
    <Stack>
      <Input label=${JSON.stringify(sample.note)} value={note} onChange={setNote} />
      <Select label="I/l/1 · 中文・日本語・English" value={mode} options={["small", "normal", "large"]} onChange={setMode} />
      <Button label={${JSON.stringify(sample.action)} + " · " + count} onClick={() => setCount(count + 1)} />
      <Text>{note}</Text>
      <Badge label=${JSON.stringify(sample.secondary)} tone="info" />
    </Stack>
  </Card>;
}`;
}
