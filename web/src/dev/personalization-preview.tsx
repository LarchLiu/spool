import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { appearancePreferences, documentAppearance } from "../appearance";
import { typographyPreferences } from "../typography";
import { themeLibrary } from "../theme-library-runtime";
import { usePresentation } from "../use-presentation";
import { PersonalizationSettingsPanel } from "../personalization-settings-panel";
import { CustomSelect } from "../custom-select";
import {
  languages,
  parsePreferences,
  type UIPreferences,
} from "../preferences";
import {
  ChatComposer,
  ChatComposerControls,
  ChatComposerInput,
} from "../chat-composer";
import { ComposerSendButton } from "../composer-send-button";
import { UserMessage } from "../user-message";
import { MarkdownMessage } from "../markdown-message";
import fixtures from "../../../ui/typography-fixtures.json";
import "../style.css";
import "./personalization-preview.css";

if (!import.meta.env.DEV) throw new Error("个性化预览不能在生产环境运行。");

const verifyUIKey = "spool.p5-verify.ui";
function PersonalizationPreview({ persistUI }: { persistUI: boolean }) {
  const [ui, setUI] = useState<UIPreferences>(() => {
    const saved = persistUI ? localStorage.getItem(verifyUIKey) : null;
    return saved
      ? parsePreferences(saved)
      : { theme: "light", language: "zh-CN" };
  });
  useEffect(() => {
    // 仅安装态测试入口启用；调用者必须使用自有临时浏览器 profile。
    if (persistUI) localStorage.setItem(verifyUIKey, JSON.stringify(ui));
  }, [persistUI, ui]);
  const { t, locale } = usePresentation(ui);
  const [draft, setDraft] = useState("");
  const sample = fixtures.samples[locale];
  const stores = {
    appearance: appearancePreferences(),
    typography: typographyPreferences(),
  };
  useEffect(() => {
    Object.assign(window, {
      spoolPersonalization: {
        ...stores,
        library: themeLibrary(),
        snapshot: () => documentAppearance().getSnapshot(),
        setUI,
      },
    });
    return () => {
      delete (window as Window & { spoolPersonalization?: unknown })
        .spoolPersonalization;
    };
  }, []);
  return (
    <main className="personalization-preview">
      <header>
        <h1>{t("Personalization preview")}</h1>
        <p>
          {persistUI
            ? "PWA verification — synthetic data in a disposable browser profile only."
            : t(
                "This isolated preview does not read or write your saved preferences.",
              )}
        </p>
      </header>
      <section className="personalization-preview-settings">
        <div className="personalization-preview-original">
          <CustomSelect
            label={t("Theme")}
            value={ui.theme}
            onChange={(value) =>
              setUI((current) => ({
                ...current,
                theme: value as UIPreferences["theme"],
              }))
            }
            options={[
              { value: "system", label: t("Follow system") },
              { value: "light", label: t("Light") },
              { value: "dark", label: t("Dark") },
            ]}
          />
          <CustomSelect
            label={t("Language")}
            value={ui.language}
            onChange={(value) =>
              setUI((current) => ({
                ...current,
                language: value as UIPreferences["language"],
              }))
            }
            options={languages.map(([value, label]) => ({ value, label }))}
          />
        </div>
        <PersonalizationSettingsPanel
          stores={stores}
          library={themeLibrary()}
          t={t}
        />
      </section>
      <section
        className="personalization-preview-sample"
        aria-label={t("Example message")}
      >
        <div className="nav-chat active">
          <button type="button" className="nav-chat-open">
            <span className="nav-chat-title">{t("Selected conversation")}</span>
          </button>
        </div>
        <div className="user-row">
          <div className="user-message">
            <UserMessage
              text={t("A readable interface keeps your choices independent.")}
              t={t}
            />
          </div>
        </div>
        <div className="assistant-text">
          <MarkdownMessage t={t}>
            {`${sample.paragraph}\n\n[${t("Read more")}](#preview-code)\n\n\`\`\`js\nconst appearance = { textSize: "large" };\n\`\`\``}
          </MarkdownMessage>
        </div>
        <ChatComposer onSubmit={(event) => event.preventDefault()}>
          <ChatComposerInput
            value={draft}
            aria-label={t("Preview input")}
            placeholder={sample.input}
            onChange={(event) => setDraft(event.target.value)}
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
    </main>
  );
}

const persistUI = document.documentElement.dataset.p5Pwa === "true";
createRoot(document.getElementById("root")!).render(
  <PersonalizationPreview persistUI={persistUI} />,
);
