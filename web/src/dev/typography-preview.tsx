import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useState,
  type CSSProperties,
} from "react";
import { createRoot } from "react-dom/client";
import { FileDiff } from "@pierre/diffs/react";
import { parseDiffFromFile } from "@pierre/diffs";
import { AutosizeTextarea } from "../autosize-textarea";
import { MarkdownMessage } from "../markdown-message";
import { UserMessage } from "../user-message";
import { Card, Row, TextField, Toggle } from "../settings-ui";
import { ToolActivityList } from "../tool-activity";
import { SidebarChatTime } from "../sidebar-chat-list";
import { KanbanBoard } from "../kanban/board";
import { WikiReader } from "../wiki/reader";
import type { WikiHost } from "../wiki/host";
import type { WikiBundle } from "../wiki/model";
import { translator } from "../i18n";
import type { Locale } from "../preferences";
import { measureTypography } from "./typography-measurements";
import { AppearancePreviewControls } from "./appearance-preview";
import {
  useAppearance,
  useAppearancePreferences,
  notifyAppearanceTheme,
} from "../appearance";
import {
  readingWidthEnabled,
  type AppearancePreferences,
} from "../appearance-preferences";
import { resolveThemePalette } from "../theme-palette";
import {
  composerBorderColor,
  derivedComposerColors,
  derivedIUIColors,
  derivedPeopleColors,
} from "../derived-iui-palette";
import { resolvePaletteColors } from "../palette-audit";
import { classicPalette } from "../generated/palette";
import {
  typographyPreferences,
  TypographyReady,
  useTypographyPreferences,
  notifyTypographyEnvironment,
} from "../typography";
import {
  protectTypographyScroll,
  typographyRevision,
  layoutRevision,
} from "../typography-layout";
import { resolveTypography, typographyTokens } from "../generated/typography";
import "../generated/typography.css";
import {
  candidateSizes,
  fixtures,
  previewIntelligentUI,
  previewMarkdown,
  previewRoles,
  tiers,
  type PreviewConfiguration,
  type PreviewMode,
} from "./typography-samples";
import "../style.css";
import "../settings.css";
import "../wiki/reader.css";
import "../kanban/common.css";
import "../meetings.css";
import "./typography-preview.css";

if (!import.meta.env.DEV) throw new Error("排版预览不能在生产环境运行。");

const params = new URLSearchParams(location.search);
const initialLocale = params.get("locale");
const initialMode = params.get("mode");
const denied = async () => {
  throw new Error("开发预览不执行宿主操作。");
};
const timestamp = Date.parse(fixtures.timestamp);
const previewPreferences = typographyPreferences();
if (initialMode === "small" || initialMode === "large")
  void previewPreferences.update(initialMode).catch(() => {});

function Preview() {
  const [locale, setLocale] = useState<Locale>(
    initialLocale === "en" || initialLocale === "ja" ? initialLocale : "zh-CN",
  );
  const [theme, setTheme] = useState(
    params.get("theme") === "dark" ? "dark" : "light",
  );
  const [configuration, setConfiguration] = useState<PreviewConfiguration>(
    params.get("configuration") === "candidate" ? "candidate" : "baseline",
  );
  const preference = useTypographyPreferences();
  const appearancePreference = useAppearancePreferences();
  const appearance = useAppearance();
  const [previewPalette, setPreviewPalette] = useState<
    AppearancePreferences["palette"] | undefined
  >();
  const mode = preference.textSize;
  const setMode = (value: PreviewMode) => {
    void previewPreferences.update(value).catch(() => {});
  };
  useLayoutEffect(() => {
    const history = document.querySelector<HTMLElement>(".tp-history");
    if (history)
      return protectTypographyScroll(
        history,
        () =>
          history.scrollHeight - history.clientHeight - history.scrollTop < 90,
      );
  }, []);
  const [lineHeight, setLineHeight] = useState(
    String(typographyTokens.lineHeights.reading),
  );
  const sharedReadingWidth = `${typographyTokens.widths.readingMaxWidth.value}em`;
  const [readingWidth, setReadingWidth] = useState(sharedReadingWidth);
  const [bodyCandidate, setBodyCandidate] = useState("shared");
  const [density, setDensity] = useState("normal");
  const [viewportWidth, setViewportWidth] = useState("auto");
  const sample = fixtures.samples[locale];
  const [draft, setDraft] = useState(sample.input);
  const [note, setNote] = useState(sample.note);
  const [enabled, setEnabled] = useState(true);
  const t = useMemo(() => translator(locale), [locale]);
  const markdown = useMemo(() => previewMarkdown(locale), [locale]);
  const source = useMemo(() => previewIntelligentUI(locale), [locale]);
  const [report, setReport] = useState("");
  const [showReport, setShowReport] = useState(false);
  // 不读取也不写入正式偏好；仅影响这个独立预览文档。
  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    document.documentElement.lang = locale;
    notifyAppearanceTheme(theme === "dark" ? "dark" : "light");
  }, [theme, locale]);
  const updatePreviewEnvironment = (
    next: Partial<{
      configuration: PreviewConfiguration;
      locale: Locale;
      lineHeight: string;
      bodyCandidate: string;
      readingWidth: string;
      density: string;
      viewportWidth: string;
    }>,
    apply: () => void,
  ) => {
    // 在 React 提交新的属性和样式前捕获阅读位置，保留同一批次的原锚点。
    notifyTypographyEnvironment(
      JSON.stringify([
        next.configuration ?? configuration,
        next.locale ?? locale,
        next.lineHeight ?? lineHeight,
        next.bodyCandidate ?? bodyCandidate,
      ]),
      JSON.stringify([
        next.readingWidth ?? readingWidth,
        next.density ?? density,
        next.viewportWidth ?? viewportWidth,
      ]),
      apply,
    );
  };
  useLayoutEffect(() => {
    updatePreviewEnvironment({}, () => {});
  }, [
    configuration,
    locale,
    lineHeight,
    bodyCandidate,
    readingWidth,
    density,
    viewportWidth,
  ]);
  const wiki = useMemo<WikiHost>(() => {
    const revision = {
      revision_id: "typography-baseline",
      parent_revision_id: "",
      kind: "create" as const,
      created_at: fixtures.timestamp,
      source_sha: "synthetic",
      source_dirty: false,
      validation: "passed" as const,
      summary: sample.title,
    };
    const bundle: WikiBundle = {
      project_id: "typography-preview",
      account_id: "synthetic",
      project_name: sample.title,
      status: "published",
      updating: false,
      state: {
        revision_id: revision.revision_id,
        source_sha: "synthetic",
        source_dirty: false,
        updated_at: fixtures.timestamp,
      },
      revision,
      revisions: [revision],
      documents: [
        { path: "index.md", title: sample.heading, content: markdown },
      ],
      graph: {},
      changes: "",
    };
    return {
      project: bundle.project_id,
      account: bundle.account_id,
      server: "synthetic",
      locale,
      t,
      read: async () => structuredClone(bundle),
      source: denied,
      questions: {
        agents: async () => ({ agents: [], can_ask: false }),
        permissions: denied,
        create: denied,
        read: denied,
        history: denied,
        send: denied,
        queue: denied,
        stop: denied,
        approve: denied,
      },
    };
  }, [locale, markdown, sample, t]);
  const effectiveAppearance = appearancePreference.preferences;
  const codeTier = resolveTypography("text.code", mode).sizeTier;
  const codeOffset =
    effectiveAppearance.code.code_size === "smaller"
      ? -1
      : effectiveAppearance.code.code_size === "larger"
        ? 1
        : 0;
  const codeIndex = Math.max(
    0,
    Math.min(tiers.length - 1, tiers.indexOf(codeTier) + codeOffset),
  );
  const palette = previewPalette ?? effectiveAppearance.palette;
  const resolvedPalette = useMemo(
    () =>
      resolveThemePalette(palette, theme === "dark" ? "dark" : "light", {
        moreContrast: appearance.moreContrast,
        reduceTransparency: appearance.reduceTransparency,
      }),
    [palette, theme, appearance.moreContrast, appearance.reduceTransparency],
  );
  const variables: CSSProperties & Record<string, string> = {
    "--tp-reading-font-size":
      bodyCandidate === "reading-16" ? "1rem" : "var(--text-body-font-size)",
    "--tp-reading-line-height":
      effectiveAppearance.reading.reading_spacing === "compact"
        ? String(typographyTokens.presentation.readingSpacing.compact)
        : effectiveAppearance.reading.reading_spacing === "relaxed"
          ? String(typographyTokens.presentation.readingSpacing.relaxed)
          : lineHeight,
    "--tp-reading-width":
      readingWidthEnabled &&
      effectiveAppearance.reading.reading_width !== "normal"
        ? `calc(${typographyTokens.presentation.readingWidth[effectiveAppearance.reading.reading_width]} * var(--tp-reading-font-size))`
        : readingWidth === "100%"
          ? readingWidth
          : `calc(${typographyTokens.widths.readingMaxWidth.value} * var(--tp-reading-font-size))`,
    "--tp-reading-font":
      effectiveAppearance.reading.reading_font === "serif"
        ? typographyTokens.fonts.serif.web
        : typographyTokens.fonts.system.web,
    "--text-code-font-size": `${typographyTokens.fontSizes[tiers[codeIndex]][mode] / 16}rem`,
  };
  // 历史基线只在场景根还原旧色板，不让正式运行时的新默认值污染迁移前对照。
  Object.assign(
    variables,
    configuration === "candidate"
      ? {
          ...resolvedPalette.colors,
          "--composer-border-color": composerBorderColor(
            resolvedPalette,
            palette,
            appearance.moreContrast,
          ),
          ...derivedComposerColors(
            resolvedPalette.colors,
            appearance.moreContrast,
          ),
          ...derivedPeopleColors(
            resolvedPalette.colors,
            appearance.moreContrast,
          ),
          ...derivedIUIColors(
            resolvedPalette.colors,
            theme === "dark" ? "dark" : "light",
            appearance.moreContrast,
          ),
        }
      : {
          ...classicPalette[theme === "dark" ? "dark" : "light"],
          "--composer-border-color":
            classicPalette[theme === "dark" ? "dark" : "light"][
              "--border-strong"
            ],
          ...derivedComposerColors(
            resolvePaletteColors(
              classicPalette[theme === "dark" ? "dark" : "light"],
            ),
          ),
          ...derivedPeopleColors(
            resolvePaletteColors(
              classicPalette[theme === "dark" ? "dark" : "light"],
            ),
          ),
          ...derivedIUIColors(
            resolvePaletteColors(
              classicPalette[theme === "dark" ? "dark" : "light"],
            ),
            theme === "dark" ? "dark" : "light",
          ),
        },
  );
  const measure = () => ({
    fixture: { version: fixtures.version, timestamp: fixtures.timestamp },
    configuration,
    mode,
    typographyRevision: typographyRevision(),
    layoutRevision: layoutRevision(),
    appearance,
    appearancePersistence: appearancePreference.status,
    persistence: preference.status,
    theme,
    locale,
    readingLineHeight: lineHeight,
    readingWidth,
    density,
    ...measureTypography(document.getElementById("typography-scenes")!),
  });
  useEffect(() => {
    Object.assign(window, {
      spoolTypographyPreview: { measure, preferences: previewPreferences },
    });
    return () => {
      delete (window as Window & { spoolTypographyPreview?: unknown })
        .spoolTypographyPreview;
    };
  });

  return (
    <div className="tp-preview">
      <header className="tp-controls">
        <h1>Spool 排版开发预览 · P4 校准</h1>
        <p>
          仅合成数据，不访问真实账号或偏好。对照历史基线与共享定稿；本页实验不是
          P5 设置入口。
        </p>
        <div className="tp-control-row">
          <label>
            配置
            <select
              aria-label="配置"
              value={configuration}
              onChange={(e) => {
                const value = e.target.value as PreviewConfiguration;
                updatePreviewEnvironment({ configuration: value }, () =>
                  setConfiguration(value),
                );
              }}
            >
              <option value="baseline">历史基线（迁移前样式）</option>
              <option value="candidate">共享定稿（可做局部对比）</option>
            </select>
          </label>
          <label>
            主题
            <select
              aria-label="主题"
              value={theme}
              onChange={(e) => setTheme(e.target.value)}
            >
              <option value="light">浅色</option>
              <option value="dark">深色</option>
            </select>
          </label>
          <label>
            语言
            <select
              aria-label="语言"
              value={locale}
              onChange={(e) => {
                const value = e.target.value as Locale;
                updatePreviewEnvironment({ locale: value }, () =>
                  setLocale(value),
                );
              }}
            >
              <option value="zh-CN">简体中文</option>
              <option value="en">English</option>
              <option value="ja">日本語</option>
            </select>
          </label>
          <label>
            字号
            <select
              aria-label="实验字号"
              disabled={configuration === "baseline"}
              value={mode}
              onChange={(e) => setMode(e.target.value as PreviewMode)}
            >
              <option value="small">小字</option>
              <option value="normal">正常</option>
              <option value="large">大字</option>
            </select>
          </label>
          <label>
            正文方案
            <select
              aria-label="正文方案"
              disabled={configuration === "baseline"}
              value={bodyCandidate}
              onChange={(e) => {
                const value = e.target.value;
                const nextLineHeight =
                  value === "reading-16"
                    ? "1.6"
                    : String(typographyTokens.lineHeights.reading);
                updatePreviewEnvironment(
                  { lineHeight: nextLineHeight, bodyCandidate: value },
                  () => {
                    setBodyCandidate(value);
                    setLineHeight(nextLineHeight);
                  },
                );
              }}
            >
              <option value="shared">共享字阶 / 共享行高</option>
              <option value="reading-16">仅阅读对比：16px / 1.6</option>
            </select>
          </label>
          <label>
            正文行高
            <select
              aria-label="正文行高"
              disabled={configuration === "baseline"}
              value={lineHeight}
              onChange={(e) => {
                const value = e.target.value;
                updatePreviewEnvironment({ lineHeight: value }, () =>
                  setLineHeight(value),
                );
              }}
            >
              {["1.6", "1.75", "1.85"].map((value) => (
                <option key={value}>{value}</option>
              ))}
            </select>
          </label>
          <label>
            阅读宽度
            <select
              aria-label="阅读宽度"
              disabled={configuration === "baseline"}
              value={readingWidth}
              onChange={(e) => {
                const value = e.target.value;
                updatePreviewEnvironment({ readingWidth: value }, () =>
                  setReadingWidth(value),
                );
              }}
            >
              <option value="100%">现有宽度</option>
              <option value={sharedReadingWidth}>
                {sharedReadingWidth} 共享上限
              </option>
            </select>
          </label>
          <label>
            场景间距
            <select
              aria-label="场景间距"
              disabled={configuration === "baseline"}
              value={density}
              onChange={(e) => {
                const value = e.target.value;
                updatePreviewEnvironment({ density: value }, () =>
                  setDensity(value),
                );
              }}
            >
              <option value="normal">正常</option>
              <option value="comfortable">宽松</option>
            </select>
          </label>
          <label>
            场景宽度
            <select
              aria-label="场景宽度"
              value={viewportWidth}
              onChange={(e) => {
                const value = e.target.value;
                updatePreviewEnvironment({ viewportWidth: value }, () =>
                  setViewportWidth(value),
                );
              }}
            >
              <option value="auto">当前窗口</option>
              {["320", "768", "1280"].map((value) => (
                <option key={value} value={value}>
                  {value}px（窗口不足时以可用宽度为准）
                </option>
              ))}
            </select>
          </label>
          <button
            type="button"
            disabled={configuration === "baseline"}
            onClick={() => {
              void previewPreferences.reset().catch(() => {});
            }}
          >
            恢复实验默认
          </button>
          <button
            type="button"
            onClick={() => {
              setReport(JSON.stringify(measure(), null, 2));
              setShowReport(true);
            }}
          >
            记录布局测量
          </button>
        </div>
        <p role="status">
          {configuration === "baseline"
            ? "历史基线：仅在开发场景还原迁移前的字号、行高和间距。"
            : `共享方案局部预览：${mode}；七档 ${candidateSizes[mode].join(" / ")}；正文行高 ${lineHeight}；阅读宽度 ${readingWidth}；场景间距 ${density}。`}
        </p>
        {preference.error && <p role="alert">{preference.error}</p>}
        <AppearancePreviewControls
          enabled={configuration === "candidate"}
          onPreview={setPreviewPalette}
        />
        {showReport && (
          <details open>
            <summary>布局报告（复制后保存；不会写入偏好）</summary>
            <pre className="tp-report">{report}</pre>
          </details>
        )}
      </header>
      <main
        id="typography-scenes"
        className="tp-scenes"
        data-configuration={configuration}
        data-body-candidate={bodyCandidate}
        data-text-size={mode}
        data-density={
          effectiveAppearance.layout.density === "normal"
            ? density
            : effectiveAppearance.layout.density
        }
        data-code-theme={effectiveAppearance.code.code_theme}
        data-motion={appearance.reduceMotion ? "reduce" : "system"}
        data-corner={effectiveAppearance.layout.corner_style}
        style={{
          ...variables,
          maxWidth: viewportWidth === "auto" ? undefined : `${viewportWidth}px`,
        }}
      >
        <section className="tp-section">
          <h2>字阶与角色 · 实验展示</h2>
          <p>
            字阶样本引用共享定义；下方场景可切回历史基线，或局部比较阅读参数。
          </p>
          <div className="tp-tier-list">
            {tiers.map((tier, index) => (
              <p
                data-typography={`tier-${tier}`}
                key={tier}
                style={{ fontSize: `${candidateSizes[mode][index] / 16}rem` }}
              >
                {tier} · {candidateSizes[mode][index]} · 中文・日本語・English ·
                I/l/1
              </p>
            ))}
          </div>
          <div className="tp-role-list">
            {previewRoles.map(([role]) => {
              const text = resolveTypography(role, mode);
              return (
                <p
                  data-typography={`role-${role}`}
                  data-role={role}
                  key={role}
                  style={{
                    fontSize: text.fontSizeRem,
                    fontFamily: text.fontFamily,
                    fontWeight: text.fontWeight,
                    lineHeight: text.lineHeight,
                    letterSpacing: `${text.letterSpacingEm}em`,
                    color: text.color,
                  }}
                >
                  {role} · {sample.heading} · 0123456789
                </p>
              );
            })}
          </div>
        </section>
        <section className="tp-section tp-navigation">
          <h2>导航、长名称与时间</h2>
          <div className="tp-sidebar">
            <div className="nav-chat active" data-typography="navigation">
              <button
                type="button"
                className="nav-chat-open"
                title={sample.navigation}
                aria-label={sample.navigation}
              >
                <span className="nav-chat-title">{sample.navigation}</span>
                <SidebarChatTime
                  timestamp={timestamp}
                  locale={locale}
                  active={false}
                />
              </button>
            </div>
          </div>
        </section>
        <section className="tp-section">
          <h2>聊天、六级标题、列表、引用、宽表格与代码</h2>
          <div className="tp-history" data-typography-history>
            <div data-anchor-id="user-1" data-typography="user-message">
              <UserMessage
                text={Array.from({ length: 10 }, () => sample.paragraph).join(
                  "\n\n",
                )}
                t={t}
              />
            </div>
            <div
              className="assistant-text"
              data-anchor-id="assistant-1"
              data-typography="assistant"
            >
              <MarkdownMessage t={t}>{markdown}</MarkdownMessage>
            </div>
            <div
              className="assistant-text"
              data-anchor-id="assistant-2"
              data-typography="long-response"
            >
              <MarkdownMessage t={t}>
                {Array.from({ length: 8 }, () => sample.paragraph).join("\n\n")}
              </MarkdownMessage>
            </div>
          </div>
        </section>
        <section className="tp-section">
          <h2>多行输入与语音提示 · 仅样式，不启动录音</h2>
          <div className="composer" data-typography="composer">
            <AutosizeTextarea
              aria-label="合成多行草稿"
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              maxRows={6}
            />
            <button className="composer-voice-hint" type="button">
              {sample.secondary}
            </button>
          </div>
        </section>
        <section className="tp-section settings-app" data-typography="settings">
          <h2>设置行 · 页面内模拟</h2>
          <Card title={sample.title}>
            <TextField
              title={sample.note}
              help={sample.secondary}
              value={note}
              onChange={setNote}
            />
            <Row title={sample.action} help={sample.secondary}>
              <Toggle
                label={sample.action}
                value={enabled}
                onChange={setEnabled}
              />
            </Row>
          </Card>
        </section>
        <section className="tp-section">
          <h2>工具摘要与详情</h2>
          <div data-typography="tools">
            <ToolActivityList
              t={t}
              live
              summary={sample.task}
              parts={[
                {
                  id: "tool-1",
                  role: "assistant",
                  kind: "tool_use",
                  name: "read",
                  text: '{"file_path":"src/components/LongUnbrokenComponentName.tsx"}',
                },
                {
                  id: "tool-1",
                  role: "tool",
                  kind: "tool_result",
                  name: "read",
                  text: sample.paragraph,
                },
              ]}
            />
          </div>
          <h3>Diff · 检查 Shadow DOM 内实际文字</h3>
          <div className="tool-diff" data-typography="diff">
            <FileDiff
              fileDiff={parseDiffFromFile(
                { name: "typography.ts", contents: 'const label = "I/l/1";\n' },
                {
                  name: "typography.ts",
                  contents: 'const label = "中文・日本語・English · I/l/1";\n',
                },
              )}
              options={{
                themeType:
                  effectiveAppearance.code.code_theme === "auto"
                    ? theme === "dark"
                      ? "dark"
                      : "light"
                    : effectiveAppearance.code.code_theme,
                diffStyle: "unified",
              }}
            />
          </div>
        </section>
        <section className="tp-section">
          <h2>IUI 表单 · 生产 Markdown 与 Worker</h2>
          <div className="assistant-text" data-typography="iui">
            <MarkdownMessage
              t={t}
              intelligentUI={{
                enabled: true,
                scopeId: "typography-preview",
                sourceKind: "ai",
                allowEOFClose: true,
                locale,
              }}
            >{`\`\`\`intelligent-ui\n${source}\n\`\`\`\n`}</MarkdownMessage>
          </div>
        </section>
        <section className="tp-section">
          <h2>Wiki · 生产 Reader 与内存 Host</h2>
          <div className="tp-wiki" data-typography="wiki">
            <WikiReader host={wiki} />
          </div>
        </section>
        <section className="tp-section">
          <h2>看板 · 生产 Board 与只读合成 API</h2>
          <div className="tp-board" data-typography="kanban">
            <KanbanBoard
              account="synthetic"
              project={{
                id: "typography-preview",
                name: sample.title,
                archived: false,
                shared_chats: false,
              }}
              t={t}
            />
          </div>
        </section>
        <section className="tp-section">
          <h2>会议 · 生产样式的合成转录（不是录音会话）</h2>
          <div className="meeting-room tp-meeting" data-typography="meeting">
            <section className="meeting-pane">
              <h3>{sample.meeting}</h3>
              <ol className="meeting-transcript">
                {["00:01", "01:23", "12:34"].map((time) => (
                  <li key={time}>
                    <span className="meeting-timestamp meeting-timestamp-static">
                      {time}
                    </span>
                    <div>
                      <strong>{sample.speaker}</strong>
                      <p>{sample.paragraph}</p>
                    </div>
                  </li>
                ))}
              </ol>
            </section>
          </div>
        </section>
      </main>
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <TypographyReady>
    <Preview />
  </TypographyReady>,
);
