import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { ApplicationBoundary } from "../application-boundary";
import {
  ChatComposer,
  ChatComposerInput,
  ChatComposerControls,
} from "../chat-composer";
import { UserMessage } from "../user-message";
import { ComposerSendButton } from "../composer-send-button";
import { MarkdownMessage } from "../markdown-message";
import { MessageFooter } from "../message-footer";
import { SidebarChatTime } from "../sidebar-chat-list";
import { usePresentation } from "../use-presentation";
import { typographyPreferences } from "../typography";
import {
  appearancePreferences,
  documentAppearance,
} from "../appearance";
import { createLatestScroll } from "../latest-scroll";
import {
  protectTypographyScroll,
  cancelTypographyScroll,
} from "../typography-layout";
import type { UIPreferences } from "../preferences";
import fixtures from "../../../ui/typography-fixtures.json";
import "../style.css";
import "./chat-presentation-preview.css";

if (!import.meta.env.DEV) throw new Error("聊天呈现预览不能在生产环境运行。");

function ChatPresentationPreview() {
  const [ui, setUI] = useState<UIPreferences>({
    theme: "light",
    language: "zh-CN",
  });
  const { t, locale } = usePresentation(ui);
  const sample = fixtures.samples[locale];
  const [draft, setDraft] = useState(sample.input);
  const history = useRef<HTMLDivElement>(null);
  const latestScroll = useRef<ReturnType<typeof createLatestScroll> | null>(null);
  const [submitted, setSubmitted] = useState(0);
  useLayoutEffect(() => {
    const controller = createLatestScroll(history.current!);
    latestScroll.current = controller;
    return () => {
      controller.dispose();
      latestScroll.current = null;
    };
  }, []);
  useLayoutEffect(
    () =>
      protectTypographyScroll(history.current!, () => {
        const node = history.current!;
        return node.scrollHeight - node.clientHeight - node.scrollTop < 90;
      }),
    [],
  );
  useEffect(() => {
    Object.assign(window, {
      spoolChatPresentation: {
        typography: typographyPreferences(),
        appearance: appearancePreferences(),
        snapshot: () => documentAppearance().getSnapshot(),
        setUI,
        submitted: () => submitted,
      },
    });
    return () => {
      delete (window as Window & { spoolChatPresentation?: unknown })
        .spoolChatPresentation;
    };
  }, [submitted]);
  const latest = () => {
    cancelTypographyScroll(history.current!);
    latestScroll.current?.latest();
  };
  const timestamp = Date.parse(fixtures.timestamp);
  const longPath = "src/components/LongUnbrokenComponentName.tsx";
  const readingMarkdown = [
    sample.paragraph,
    sample.paragraph,
    ...Array.from(
      { length: 6 },
      (_, index) => `${"#".repeat(index + 1)} ${sample.heading}`,
    ),
    `- ${sample.paragraph}\n  - ${sample.quote}\n    - ${sample.secondary}`,
    `1. ${sample.paragraph}\n2. ${sample.secondary}`,
    `> ${sample.quote}\n>\n> > ${sample.paragraph}`,
    `\`\`\`text\n${longPath.repeat(4)}\n\`\`\``,
    `| ${sample.heading} | ${sample.secondary} |\n| --- | --- |\n| ${longPath} | ${sample.paragraph} |`,
    `> ${sample.quote}\n>\n> \`\`\`text\n> ${longPath.repeat(4)}\n> \`\`\``,
    `> | ${sample.heading} | ${sample.secondary} |\n> | --- | --- |\n> | ${longPath} | ${sample.paragraph} |`,
    `[${sample.heading}](https://example.invalid) · **${sample.secondary}** · *${sample.quote}* · \`inline-code\``,
  ].join("\n\n");
  return (
    <main className="cp-preview">
      <aside className="cp-sidebar">
        <div className="nav-chat active">
          <button className="nav-chat-open" title={sample.navigation}>
            <span className="nav-chat-title">{sample.navigation}</span>
          </button>
          <SidebarChatTime timestamp={timestamp} locale={locale} />
        </div>
      </aside>
      <section className="workspace">
        <header>
          <span>{sample.title}</span>
          <button onClick={latest}>{t("Latest")}</button>
        </header>
        <div className="history" ref={history} tabIndex={0}>
          <div className="history-inner">
            {Array.from({ length: 12 }, (_, index) => (
              <section
                className="turn"
                key={index}
                data-anchor-id={`turn-${index}`}
              >
                <div className="user-row">
                  <div className="user-message">
                    <UserMessage
                      text={Array.from(
                        { length: 10 },
                        () => sample.paragraph,
                      ).join("\n\n")}
                      t={t}
                    />
                    <MessageFooter
                      role="user"
                      author={sample.speaker}
                      text={sample.paragraph}
                      timestamp={timestamp}
                      locale={locale}
                      t={t}
                    />
                  </div>
                </div>
                {index === 0 && (
                  <div className="user-row cp-rich-user">
                    <div className="user-message">
                      <UserMessage text={readingMarkdown} t={t} />
                    </div>
                  </div>
                )}
                <div
                  className={`assistant-text${index === 0 ? " cp-rich" : ""}`}
                >
                  <MarkdownMessage t={t}>
                    {index === 0
                      ? readingMarkdown
                      : `${sample.paragraph}\n\n${sample.paragraph}\n\n[${sample.heading}](https://example.invalid)\n\n> ${sample.quote}\n\n**${sample.secondary}**`}
                  </MarkdownMessage>
                </div>
                <MessageFooter
                  role="assistant"
                  text={sample.paragraph}
                  timestamp={timestamp}
                  locale={locale}
                  t={t}
                />
              </section>
            ))}
          </div>
        </div>
        <div className="composer-wrap">
          <ChatComposer
            onSubmit={(event) => {
              event.preventDefault();
              setSubmitted((value) => value + 1);
            }}
          >
            <ChatComposerInput
              aria-label="P3 合成草稿"
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              onSubmitAction={() => setSubmitted((value) => value + 1)}
            />
            <ChatComposerControls
              tools={<span className="composer-hint">{sample.secondary}</span>}
              actions={
                <>
                  <button type="button" className="picker-summary">
                    <span>Codex</span>
                  </button>
                  <button type="button" className="permission-summary">
                    {sample.action}
                  </button>
                  <ComposerSendButton
                    active={false}
                    stopping={false}
                    disabled={false}
                    t={t}
                    onStop={() => {}}
                  />
                </>
              }
            />
          </ChatComposer>
        </div>
      </section>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(
  <ApplicationBoundary>
    <ChatPresentationPreview />
  </ApplicationBoundary>,
);
