import { useState, type CSSProperties } from "react";
import type { AppearancePreferences } from "./appearance-preferences";
import { resolveCodeTheme } from "./code-presentation";
import type { ThemeOptions, ThemePalette } from "./theme-palette";
import type { Translator } from "./i18n";
import type { TextSize } from "./generated/typography";
import {
  composerBorderColor,
  derivedComposerColors,
  derivedIUIColors,
  derivedPeopleColors,
} from "./derived-iui-palette";
import {
  ChatComposer,
  ChatComposerControls,
  ChatComposerInput,
} from "./chat-composer";
import { ComposerSendButton } from "./composer-send-button";
import { UserMessage } from "./user-message";
import { MarkdownMessage } from "./markdown-message";

export function ThemeDraftPreview({
  palette,
  preferences,
  options,
  textSize,
  codeTheme,
  t,
}: {
  palette: ThemePalette;
  preferences: AppearancePreferences["palette"];
  options: ThemeOptions;
  textSize: TextSize;
  codeTheme: AppearancePreferences["code"]["code_theme"];
  t: Translator;
}) {
  const [text, setText] = useState("");
  const colors = palette.colors;
  const codeMode = resolveCodeTheme(codeTheme, palette.mode);
  const followsTheme = codeTheme === "theme";
  const style = {
    ...colors,
    ...derivedComposerColors(colors, options.moreContrast),
    ...derivedPeopleColors(colors, options.moreContrast),
    ...derivedIUIColors(colors, palette.mode, options.moreContrast),
    "--composer-border-color": composerBorderColor(
      palette,
      preferences,
      options.moreContrast,
    ),
    "--preview-code-bg": followsTheme ? "var(--input)" : `var(--code-block-${codeMode}-bg, var(--input))`,
    "--preview-code-fg": followsTheme ? "var(--text)" : `var(--code-block-${codeMode}-fg, var(--text))`,
    "--preview-code-selection": followsTheme ? "var(--selected)" : `var(--code-block-${codeMode}-selection, var(--selected))`,
    "--preview-code-color-scheme": codeMode,
    colorScheme: palette.mode,
  } as CSSProperties;
  return (
    <section
      className="theme-draft-preview"
      style={style}
      data-theme-preview={palette.mode}
      data-preview-code={codeMode}
      data-text-size={textSize}
      aria-label={t(
        palette.mode === "light" ? "Light variant" : "Dark variant",
      )}
    >
      <h4>{t(palette.mode === "light" ? "Light variant" : "Dark variant")}</h4>
      {palette.fallback && (
        <p role="status">
          {t(
            "This variant is using a readable base because its overrides conflict.",
          )}
        </p>
      )}
      <div className="nav-chat active">
        <button type="button" className="nav-chat-open">
          <span className="nav-chat-title">{t("Selected conversation")}</span>
        </button>
      </div>
      <div className="user-row">
        <div className="user-message">
          <UserMessage t={t} text={t("Example message")} />
        </div>
      </div>
      <div className="assistant-text">
        <MarkdownMessage
          t={t}
        >{`${t("A readable interface keeps your choices independent.")}\n\n[${t("Read more")}](#theme-editor-preview)\n\n\`\`\`js\nconst colors = { local: true };\n\`\`\``}</MarkdownMessage>
      </div>
      <ChatComposer onSubmit={(event) => event.preventDefault()}>
        <ChatComposerInput
          aria-label={t("Preview input")}
          placeholder={t("Preview input")}
          value={text}
          onChange={(event) => setText(event.target.value)}
          onSubmitAction={() => {}}
        />
        <ChatComposerControls
          tools={<span className="composer-hint">{t("Preview action")}</span>}
          actions={
            <ComposerSendButton
              active={false}
              stopping={false}
              disabled={false}
              t={t}
              onStop={() => {}}
            />
          }
        />
      </ChatComposer>
    </section>
  );
}
