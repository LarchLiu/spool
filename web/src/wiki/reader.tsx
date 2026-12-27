import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties } from "react";
import {
  ArrowUpRight,
  BookOpen,
  Check,
  ChevronRight,
  CircleAlert,
  CodeXml,
  Copy,
  Printer,
  FileText,
  GitBranch,
  History,
  List,
  Menu,
  MessageCircle,
  RefreshCw,
  Search,
  ShieldCheck,
  X,
} from "lucide-react";
import { MultiFileDiff } from "@pierre/diffs/react";
import { useCodeThemeOptions } from "../appearance";
import type { Components } from "react-markdown";
import { MarkdownMessage } from "../markdown-message";
import { cancelTypographyScroll, protectTypographyScroll } from "../typography-layout";
import { getIntelligentUIRuntimeHost } from "../intelligent-ui/runtime-host";
import { RenderBoundary } from "../render-boundary";
import { PlainFileSource, sourceScrollAnchors } from "../file-source";
import { PanelResizeHandle } from "../panel-resize-handle";
import { ProjectPluginTitle } from "../project-plugin-title";
import { CustomSelect } from "../custom-select";
import { appBasePath } from "../app-path";
import { APIError } from "../api";
import { copyMessageText } from "../copy-text";
import type { ProjectFile } from "../types";
import type { WikiHost } from "./host";
import { WikiQuestionWindow } from "./question-window";
import {
  defaultWikiWidths,
  fitWikiWidths,
  minimumWikiContentWidth,
  parseWikiWidths,
  wikiSidebarLimits,
} from "./layout";
import {
  changedDocuments,
  revisionRequestStatus,
  evidenceMarkdown,
  graphChanges,
  headingID,
  orderedDocuments,
  references,
  relatedDocuments,
  resolveDocument,
  sourceRef,
  type SourceRef,
  type WikiBundle,
  type RevisionContext,
} from "./model";

type QuestionWindows = {
  selected: number;
  open: boolean;
  conversations: { initial?: string; id?: string; title?: string }[];
};
const noQuestions: QuestionWindows = {
  selected: 0,
  open: false,
  conversations: [],
};
const headingInset = 26;
const positionTolerance = 1;
const printComponents: Components = {
  pre: ({ children }) => <pre>{children}</pre>,
};

function hashWikiContent(content: string): string {
  let hash = 0x811c9dc5;
  for (let i = 0; i < content.length; i++) {
    hash ^= content.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return `h${(hash >>> 0).toString(16)}`;
}

export function WikiReader({
  host,
  conversation,
  conversationRequest,
}: {
  host: WikiHost;
  conversation?: string;
  conversationRequest?: number;
}) {
  const { t } = host;
  const storageKey = `spool.wiki.v1:${location.pathname}:${host.account}:${host.project}`;
  const layoutKey = appBasePath() + "spool.wiki-layout.v1";
  const [sidebarWidths, setSidebarWidths] = useState(() => {
    try {
      return parseWikiWidths(localStorage.getItem(layoutKey));
    } catch {
      return { ...defaultWikiWidths };
    }
  });
  const [viewport, setViewport] = useState(window.innerWidth);
  const layout = useRef<HTMLDivElement>(null);
  const widths = fitWikiWidths(sidebarWidths, viewport);
  const leftMaximum = Math.min(
    wikiSidebarLimits.max,
    viewport - minimumWikiContentWidth - (viewport > 1150 ? widths.right : 0),
  );
  const rightMaximum = Math.min(
    wikiSidebarLimits.max,
    viewport - minimumWikiContentWidth - widths.left,
  );
  const [path, setPath] = useState(() => {
    const query = new URLSearchParams(location.search).get("doc");
    try {
      return (
        query ||
        JSON.parse(sessionStorage.getItem(storageKey) || "{}").path ||
        "index.md"
      );
    } catch {
      return query || "index.md";
    }
  });
  const [bundle, setBundle] = useState<WikiBundle | null>(null);
  const [revision, setRevision] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [refresh, setRefresh] = useState(0);
  const [search, setSearch] = useState("");
  const [collapsedGroups, setCollapsedGroups] = useState<
    Record<string, boolean>
  >({});
  const [collapsedSearchGroups, setCollapsedSearchGroups] = useState<
    Record<string, boolean>
  >({});
  const [mode, setMode] = useState<"read" | "source" | "history">("read");
  const [drawer, setDrawer] = useState<"navigation" | "contents" | null>(null);
  const contentsVisible = viewport > 1150 || drawer === "contents";
  const [headings, setHeadings] = useState<
    { id: string; text: string; level: number }[]
  >([]);
  const [activeHeading, setActiveHeading] = useState("");
  const [source, setSource] = useState<SourceRef | null>(null);
  const [copyFeedback, setCopyFeedback] = useState<"copied" | "failed" | null>(
    null,
  );
  const copyRequest = useRef(0);
  const [questions, setQuestions] = useState(noQuestions);
  const [questionAccess, setQuestionAccess] = useState(false);
  const handledConversation = useRef<{ id: string; request?: number }>(null);
  const scroll = useRef<HTMLDivElement>(null);
  const readingPage = useRef<HTMLDivElement>(null);
  const article = useRef<HTMLElement>(null);
  const inspector = useRef<HTMLElement>(null);
  const navigation = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    let active = true;
    const stops = [navigation.current, inspector.current].filter((node): node is HTMLElement => !!node).map(node => protectTypographyScroll(node, () => false, () => active && node.isConnected));
    return () => { active = false; for (const stop of stops) stop(); };
  }, [path, revision, mode, search, drawer]);
  const sections = useRef<HTMLElement[]>([]);
  const clampedAnchor = useRef<{ id: string; offset: number } | null>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const hash = useRef(decodeHash());
  const positions = useRef(
    new Map<string, { scroll: number; anchor?: string; inset?: number }>(),
  );
  // 懒加载块展开会改变前置高度；按标题与视口偏移恢复，直到用户主动滚动。
  const restoredAnchor = useRef<{ target: HTMLElement; inset: number } | null>(
    null,
  );
  const current =
    bundle?.documents.find((d) => d.path === path) ||
    bundle?.documents.find((d) => d.path === "index.md") ||
    bundle?.documents[0];
  useEffect(() => {
    if (
      !questionAccess ||
      !conversation ||
      (handledConversation.current?.id === conversation &&
        handledConversation.current.request === conversationRequest)
    )
      return;
    handledConversation.current = {
      id: conversation,
      request: conversationRequest,
    };
    setDrawer(null);
    setQuestions((previous) => {
      const selected = previous.conversations.findIndex(
        (item) => item.id === conversation,
      );
      return selected >= 0
        ? { ...previous, selected, open: true }
        : {
            selected: previous.conversations.length,
            open: true,
            conversations: [
              ...previous.conversations,
              { initial: conversation, id: conversation },
            ],
          };
    });
  }, [conversation, conversationRequest, questionAccess]);
  const related = useMemo(
    () => (bundle && current ? relatedDocuments(current, bundle) : []),
    [bundle, current],
  );
  const refs = useMemo(
    () => (current ? references(current, bundle?.graph) : []),
    [current, bundle],
  );

  useLayoutEffect(() => {
    const element = layout.current;
    if (!element) return;
    const observer = new ResizeObserver(() => setViewport(element.clientWidth));
    observer.observe(element);
    setViewport(element.clientWidth);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    try {
      localStorage.setItem(layoutKey, JSON.stringify(sidebarWidths));
    } catch {
      /* Resizing still works when storage is unavailable. */
    }
  }, [layoutKey, sidebarWidths]);

  useEffect(() => {
    let stopped = false;
    let running: AbortController | null = null;
    const revokeQuestions = () => {
      setQuestionAccess(false);
      setQuestions(noQuestions);
    };
    const load = async () => {
      running?.abort();
      const controller = new AbortController();
      running = controller;
      try {
        const value = await host.read(revision, controller.signal);
        if (controller.signal.aborted || stopped) return;
        if (
          value.account_id !== host.account ||
          value.project_id !== host.project
        ) {
          revokeQuestions();
          throw new Error(t("Project plugin is unavailable"));
        }
        setQuestionAccess(true);
        setBundle((previous) =>
          JSON.stringify(previous) === JSON.stringify(value) ? previous : value,
        );
        setError("");
      } catch (e) {
        if (!controller.signal.aborted && !stopped) {
          if (
            e instanceof APIError &&
            (e.status === 401 ||
              e.status === 403 ||
              (e.status === 404 && e.code !== "wiki_revision_unavailable"))
          )
            revokeQuestions();
          setBundle(null);
          setSource(null);
          setError((e as Error).message);
        }
      } finally {
        if (!controller.signal.aborted && !stopped) setLoading(false);
      }
    };
    setLoading(true);
    void load();
    const focus = () => {
      if (!document.hidden) void load();
    };
    const expired = () => {
      running?.abort();
      revokeQuestions();
      setBundle(null);
      setSource(null);
      setError(t("Sign in again to read this Wiki."));
      setLoading(false);
    };
    const timer = setInterval(focus, 30_000);
    window.addEventListener("focus", focus);
    document.addEventListener("visibilitychange", focus);
    window.addEventListener("auth-expired", expired);
    return () => {
      stopped = true;
      running?.abort();
      clearInterval(timer);
      window.removeEventListener("focus", focus);
      document.removeEventListener("visibilitychange", focus);
      window.removeEventListener("auth-expired", expired);
    };
  }, [host.read, host.project, host.account, revision, refresh, t]);

  useEffect(() => {
    document.title = `${bundle?.project_name || "Wiki"} · Wiki · Spool`;
  }, [bundle?.project_name]);
  useEffect(() => {
    const keyboard = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setDrawer("navigation");
        searchInput.current?.focus();
      }
      if (event.key === "Escape") {
        setSource(null);
        setDrawer(null);
      }
    };
    window.addEventListener("keydown", keyboard);
    return () => window.removeEventListener("keydown", keyboard);
  }, []);
  useEffect(() => {
    if (drawer === "navigation") searchInput.current?.focus();
  }, [drawer]);

  function readVersion(value: string) {
    setMode("read");
    setDrawer(null);
    if (value === revision) return;
    setRevision(value);
    // The latest view follows new publications even if it currently displays
    // the same snapshot as the explicitly selected revision.
    const target = value || bundle?.revisions[0]?.revision_id;
    if (target !== bundle?.revision?.revision_id) {
      setBundle(null);
      setSource(null);
    }
  }

  function open(path: string, anchor = "") {
    hash.current = anchor;
    setPath(path);
    setMode("read");
    setDrawer(null);
    const url = new URL(location.href);
    url.searchParams.set("doc", path);
    url.hash = anchor;
    window.history.replaceState(null, "", url);
    if (current?.path === path && anchor) {
      const target = article.current?.querySelector<HTMLElement>(
        `#${CSS.escape(anchor)}`,
      );
      if (target) {
        jumpToHeading(target);
        hash.current = "";
      }
    }
  }
  function linkComponents(base: string): Components {
    return {
      a: ({ href, children }) => {
        if (href?.startsWith("#wiki-source=")) {
          let ref: SourceRef | null = null;
          try {
            ref = sourceRef(decodeURIComponent(href.slice(13)));
          } catch {
            /* invalid evidence */
          }
          return (
            <button
              className="wiki-evidence"
              disabled={!ref}
              onClick={() => setSource(ref)}
            >
              {children}
              <ArrowUpRight size={10} />
            </button>
          );
        }
        const target = href ? resolveDocument(base, href) : null;
        if (target && bundle?.documents.some((d) => d.path === target.path))
          return (
            <a
              href={href}
              onClick={(event) => {
                event.preventDefault();
                open(target.path, target.hash);
              }}
            >
              {children}
            </a>
          );
        if (href && /^https?:\/\//i.test(href))
          return (
            <a href={href} target="_blank" rel="noopener noreferrer">
              {children}
            </a>
          );
        return <span title={href}>{children}</span>;
      },
    };
  }
  const components = useMemo(
    () => linkComponents(current?.path || "index.md"),
    [bundle, current],
  );
  const questionComponents = useMemo(
    () => linkComponents("index.md"),
    [bundle, current],
  );
  const revisionId = bundle?.revision?.revision_id;
  const renderedContent = useMemo(
    () => (current ? evidenceMarkdown(current.content) : ""),
    [current?.content],
  );
  const wikiUIConfig = useMemo(
    () =>
      current
        ? {
            enabled: true,
            scopeId: JSON.stringify([
              "wiki",
              host.account,
              host.project,
              current.path,
              revisionId || hashWikiContent(current.content),
            ]),
            allowEOFClose: true,
            locale: host.locale,
            streaming: false,
            sourceKind: "doc" as const,
          }
        : undefined,
    [
      host.account,
      host.project,
      current?.path,
      current?.content,
      revisionId,
      host.locale,
    ],
  );

  const wikiUIScopeId = wikiUIConfig?.scopeId;
  useEffect(() => {
    setCopyFeedback(null);
    return () => {
      copyRequest.current++;
    };
  }, [wikiUIScopeId, current?.content]);
  useEffect(() => {
    if (!copyFeedback) return;
    const timer = setTimeout(() => setCopyFeedback(null), 2000);
    return () => clearTimeout(timer);
  }, [copyFeedback]);
  useLayoutEffect(() => {
    if (!wikiUIScopeId) return;
    const host = getIntelligentUIRuntimeHost();
    // Source/read toggles retain the document, but leaving it revokes queued
    // actions and private snapshots, including on authentication loss.
    return () => host.disposeScope(wikiUIScopeId);
  }, [wikiUIScopeId]);

  useLayoutEffect(() => {
    const element = article.current;
    clampedAnchor.current = null;
    restoredAnchor.current = null;
    if (!element || mode !== "read") {
      sections.current = [];
      setHeadings([]);
      setActiveHeading("");
      return;
    }
    element.querySelectorAll<HTMLElement>("h1,h2,h3,h4,h5,h6,p,pre,table").forEach((item, index) => {
      if (!item.closest(".iui-root, .iui-block-panel")) item.dataset.anchorId = `${current?.path ?? "document"}:${index}`;
    });
    const used = new Set<string>();
    const nextSuffix = new Map<string, number>();
    const targets = [
      ...element.querySelectorAll<HTMLElement>("h1,h2,h3,h4,h5,h6"),
    ].filter((h) => !h.closest(".iui-root, .iui-block-panel"));
    const list = targets.map((h) => {
      const text = h.textContent || "";
      const slug = headingID(text);
      let id = slug;
      if (used.has(id)) {
        let suffix = nextSuffix.get(slug) ?? 1;
        do {
          id = `${slug}-${suffix++}`;
        } while (used.has(id));
        nextSuffix.set(slug, suffix);
      }
      used.add(id);
      h.id = id;
      return { id, text, level: Number(h.tagName[1]) };
    });
    sections.current = targets.filter((h) => h.tagName !== "H1");
    setHeadings(list.filter((h) => h.level > 1));
    const target = targets.find((h) => h.id === hash.current);
    hash.current = "";
    if (target) {
      jumpToHeading(target);
      return;
    }
    if (scroll.current && current) {
      let stored = positions.current.get(current.path);
      try {
        const value = JSON.parse(sessionStorage.getItem(storageKey) || "{}");
        if (
          !stored &&
          value.path === current.path &&
          Number.isFinite(value.scroll)
        )
          stored = value;
      } catch {
        /* optional position */
      }
      const anchor = targets.find((h) => h.id === stored?.anchor);
      if (anchor && Number.isFinite(stored?.inset)) {
        restoredAnchor.current = { target: anchor, inset: stored!.inset! };
        alignRestoredAnchor();
      } else {
        scroll.current.scrollTop = stored?.scroll ?? 0;
      }
    }
    rememberScroll();
  }, [current, mode, bundle?.revision?.revision_id, storageKey]);
  useLayoutEffect(() => {
    const container = scroll.current;
    const element = article.current;
    if (mode !== "read" || !container || !element) return;
    let active = true;
    const stop = protectTypographyScroll(container, () => false, () => active && article.current === element);
    return () => { active = false; stop(); };
  }, [current, mode, bundle?.revision?.revision_id]);
  useLayoutEffect(() => {
    const container = scroll.current;
    const page = readingPage.current;
    if (mode !== "read" || !current || !container || !page) return;
    const observer = new ResizeObserver(() => {
      alignRestoredAnchor();
      rememberScroll();
    });
    const releaseAnchor = () => {
      restoredAnchor.current = null;
    };
    const releaseForKey = (event: KeyboardEvent) => {
      if (
        [
          "ArrowUp",
          "ArrowDown",
          "PageUp",
          "PageDown",
          "Home",
          "End",
          " ",
        ].includes(event.key)
      )
        releaseAnchor();
    };
    container.addEventListener("wheel", releaseAnchor, { passive: true });
    container.addEventListener("touchstart", releaseAnchor, { passive: true });
    container.addEventListener("pointerdown", releaseAnchor);
    container.addEventListener("keydown", releaseForKey);
    observer.observe(container);
    observer.observe(page);
    return () => {
      observer.disconnect();
      container.removeEventListener("wheel", releaseAnchor);
      container.removeEventListener("touchstart", releaseAnchor);
      container.removeEventListener("pointerdown", releaseAnchor);
      container.removeEventListener("keydown", releaseForKey);
    };
  }, [current, mode, storageKey]);

  useLayoutEffect(() => {
    const panel = inspector.current;
    if (!contentsVisible || !panel || !activeHeading) return;
    const entry = panel.querySelector('[aria-current="location"]');
    if (!entry) return;
    const viewport = panel.getBoundingClientRect();
    const bounds = entry.getBoundingClientRect();
    if (bounds.top < viewport.top) panel.scrollTop += bounds.top - viewport.top;
    else if (bounds.bottom > viewport.bottom)
      panel.scrollTop += bounds.bottom - viewport.bottom;
  }, [activeHeading, contentsVisible, headings]);

  function alignRestoredAnchor() {
    const container = scroll.current;
    const anchor = restoredAnchor.current;
    if (!container || !anchor?.target.isConnected) return;
    const delta =
      anchor.target.getBoundingClientRect().top -
      container.getBoundingClientRect().top -
      anchor.inset;
    if (Math.abs(delta) > positionTolerance) container.scrollTop += delta;
  }

  function jumpToHeading(target: HTMLElement) {
    restoredAnchor.current = { target, inset: headingInset };
    const container = scroll.current;
    if (!container) return;
    cancelTypographyScroll(container);
    const offset =
      container.scrollTop +
      target.getBoundingClientRect().top -
      container.getBoundingClientRect().top -
      headingInset;
    container.scrollTop = offset;
    // 几个靠近页尾的标题可能共用同一滚动位置。保留明确选择的项，直到正文再次滚动。
    clampedAnchor.current =
      target.tagName !== "H1" &&
      container.scrollHeight - container.clientHeight - container.scrollTop <=
        positionTolerance
        ? { id: target.id, offset: container.scrollTop }
        : null;
    rememberScroll();
  }

  function rememberScroll() {
    const container = scroll.current;
    if (mode !== "read" || !current || !container) return;
    const { scrollTop: offset, scrollHeight, clientHeight } = container;
    const end = scrollHeight - clientHeight;
    const targets = sections.current;
    const pinned = clampedAnchor.current;
    if (
      pinned &&
      offset === pinned.offset &&
      end - offset <= positionTolerance
    ) {
      setActiveHeading(pinned.id);
    } else {
      clampedAnchor.current = null;
      if (end > positionTolerance && end - offset <= positionTolerance) {
        setActiveHeading(targets.at(-1)?.id || "");
      } else {
        const line =
          container.getBoundingClientRect().top +
          headingInset +
          positionTolerance;
        let active = "";
        for (const heading of targets) {
          if (heading.getBoundingClientRect().top > line) break;
          active = heading.id;
        }
        setActiveHeading(active);
      }
    }
    const visibleAnchor =
      [...targets]
        .reverse()
        .find(
          (heading) =>
            heading.getBoundingClientRect().top <=
            container.getBoundingClientRect().top +
              headingInset +
              positionTolerance,
        ) ?? targets[0];
    const anchorInset = visibleAnchor
      ? visibleAnchor.getBoundingClientRect().top -
        container.getBoundingClientRect().top
      : undefined;
    positions.current.set(current.path, {
      scroll: offset,
      anchor: visibleAnchor?.id,
      inset: anchorInset,
    });
    try {
      sessionStorage.setItem(
        storageKey,
        JSON.stringify({
          path: current.path,
          scroll: offset,
          anchor: visibleAnchor?.id,
          inset: anchorInset,
        }),
      );
    } catch {
      /* storage is optional */
    }
  }
  const docs = useMemo(
    () => orderedDocuments(bundle?.documents || []),
    [bundle],
  );
  const matches = docs.filter((d) =>
    `${d.title}\n${d.path}\n${d.content}`
      .toLocaleLowerCase()
      .includes(search.toLocaleLowerCase()),
  );
  const groups = [
    {
      title: "Overview" as const,
      docs: matches.filter((d) => !d.path.includes("/")),
    },
    {
      title: "Business domains" as const,
      docs: matches.filter((d) => d.path.startsWith("domains/")),
    },
    {
      title: "Business flows" as const,
      docs: matches.filter((d) => d.path.startsWith("flows/")),
    },
    {
      title: "Diagrams and models" as const,
      docs: matches.filter(
        (d) => d.path.includes("/") && !/^(domains|flows)\//.test(d.path),
      ),
    },
  ];
  function searchDocuments(value: string) {
    setSearch(value);
    setCollapsedSearchGroups({});
  }
  const version = bundle?.revision;
  const copyLabel = t(
    copyFeedback === "copied"
      ? "Markdown copied"
      : copyFeedback === "failed"
        ? "Could not copy Markdown"
        : "Copy Markdown",
  );
  const CopyIcon =
    copyFeedback === "copied"
      ? Check
      : copyFeedback === "failed"
        ? CircleAlert
        : Copy;
  return (
    <main className="wiki-shell">
      <header className="wiki-toolbar">
        <div className="wiki-brand">
          <button
            className="wiki-mobile-navigation icon"
            title={t("Documents")}
            aria-label={t("Documents")}
            aria-expanded={drawer === "navigation"}
            onClick={() =>
              setDrawer(drawer === "navigation" ? null : "navigation")
            }
          >
            <Menu size={17} />
          </button>
          <span className="wiki-brand-mark" aria-hidden="true">
            <BookOpen size={19} />
          </span>
          <ProjectPluginTitle feature="Wiki" project={bundle?.project_name} />
        </div>
        <div className="wiki-toolbar-actions">
          <div className="wiki-mode" aria-label={t("View")}>
            {(
              [
                ["read", BookOpen, "Read"],
                ["source", CodeXml, "Source"],
                ["history", History, "History"],
              ] as const
            ).map(([value, Icon, label]) => (
              <button
                key={value}
                aria-label={t(label)}
                title={t(label)}
                aria-pressed={mode === value}
                disabled={!bundle?.documents.length}
                onClick={() => {
                  setMode(value);
                  setDrawer(null);
                }}
              >
                <Icon size={14} aria-hidden="true" />
                <span>{t(label)}</span>
              </button>
            ))}
          </div>
          <button
            type="button"
            className="icon"
            aria-label={copyLabel}
            title={copyLabel}
            disabled={!current}
            onClick={async () => {
              if (!current) return;
              const request = ++copyRequest.current;
              try {
                await copyMessageText(current.content);
                if (request === copyRequest.current) setCopyFeedback("copied");
              } catch {
                if (request === copyRequest.current) setCopyFeedback("failed");
              }
            }}
          >
            <CopyIcon size={15} aria-hidden="true" />
          </button>
          <span className="message-copy-status" role="status">
            {copyFeedback ? copyLabel : ""}
          </span>
          <button
            type="button"
            className="icon"
            aria-label={t("Print document")}
            title={t("Print document")}
            disabled={!current}
            onClick={() => window.print()}
          >
            <Printer size={15} aria-hidden="true" />
          </button>
          <button
            className="wiki-ask-button"
            aria-label={t("Ask Wiki")}
            title={t("Ask Wiki")}
            disabled={
              !questionAccess || (!current && !questions.conversations.length)
            }
            onClick={() => {
              setQuestions((previous) => ({
                ...previous,
                open: true,
                conversations: previous.conversations.length
                  ? previous.conversations
                  : [{}],
              }));
              setDrawer(null);
            }}
          >
            <MessageCircle size={15} />
            <span>{t("Ask Wiki")}</span>
          </button>
          <button
            className={"icon " + (loading ? "wiki-refreshing" : "")}
            aria-label={t("Refresh")}
            title={t("Refresh")}
            onClick={() => setRefresh((n) => n + 1)}
          >
            <RefreshCw size={15} />
          </button>
          <button
            className="wiki-mobile-contents icon"
            title={t("Contents")}
            aria-label={t("Contents")}
            onClick={() => setDrawer(drawer === "contents" ? null : "contents")}
          >
            <List size={17} />
          </button>
        </div>
      </header>
      <div
        className="wiki-layout"
        ref={layout}
        style={
          {
            "--wiki-navigation-width": `${widths.left}px`,
            "--wiki-inspector-width": `${widths.right}px`,
          } as CSSProperties
        }
      >
        {drawer && (
          <button
            className="wiki-scrim"
            aria-label={t("Close")}
            onClick={() => setDrawer(null)}
          />
        )}
        <aside
          className={
            "wiki-navigation " + (drawer === "navigation" ? "is-open" : "")
          }
          aria-label={t("Documents")}
        >
          <div className="wiki-context">
            <span className="wiki-eyebrow">{t("PROJECT KNOWLEDGE")}</span>
            <div className="wiki-context-heading">
              <h1 title={bundle?.project_name || "Wiki"}>
                {bundle?.project_name || "Wiki"}
              </h1>
              {host.server && (
                <>
                  <span className="wiki-context-separator" aria-hidden="true">
                    ·
                  </span>
                  <span className="wiki-context-server" title={host.server}>
                    {host.server}
                  </span>
                </>
              )}
            </div>
          </div>
          <label className="wiki-search">
            <Search size={14} />
            <input
              ref={searchInput}
              value={search}
              onChange={(e) => searchDocuments(e.target.value)}
              placeholder={t("Search documents")}
              aria-label={t("Search documents")}
            />
            {search && (
              <button
                className="icon"
                aria-label={t("Clear search")}
                onClick={() => searchDocuments("")}
              >
                <X size={12} />
              </button>
            )}
          </label>
          <nav ref={navigation} className="wiki-document-list">
            {groups.map(
              (group) =>
                group.docs.length > 0 && (
                  <details
                    key={group.title}
                    open={
                      !(search ? collapsedSearchGroups : collapsedGroups)[
                        group.title
                      ]
                    }
                  >
                    <summary
                      data-anchor-id={`group:${group.title}`}
                      onClick={(event) => {
                        // Keep native activation and React's open state in sync;
                        // delayed toggle events can otherwise race with search.
                        event.preventDefault();
                        const update = search
                          ? setCollapsedSearchGroups
                          : setCollapsedGroups;
                        update((previous) => ({
                          ...previous,
                          [group.title]: !previous[group.title],
                        }));
                      }}
                    >
                      <h2>
                        {t(group.title)}
                        <span>{group.docs.length}</span>
                        <ChevronRight
                          className="wiki-disclosure-caret"
                          size={12}
                        />
                      </h2>
                    </summary>
                    {group.docs.map((d) => (
                      <button
                        key={d.path}
                        data-anchor-id={`document:${d.path}`}
                        className={d.path === current?.path ? "selected" : ""}
                        aria-current={
                          d.path === current?.path ? "page" : undefined
                        }
                        onClick={() => open(d.path)}
                      >
                        <FileText size={14} />
                        <span>{d.title}</span>
                        {d.path === current?.path && <ChevronRight size={12} />}
                      </button>
                    ))}
                  </details>
                ),
            )}
            {search && matches.length === 0 && (
              <p className="wiki-muted">{t("No matching documents")}</p>
            )}
          </nav>
          <div className="wiki-navigation-footer">
            <span className="wiki-status-dot" />
            {t("{count} documents", { count: docs.length })}
            <span>Spool</span>
          </div>
          <PanelResizeHandle
            side="left"
            width={widths.left}
            minWidth={wikiSidebarLimits.min}
            maxWidth={leftMaximum}
            defaultWidth={defaultWikiWidths.left}
            onResize={(left) =>
              setSidebarWidths((previous) => ({ ...previous, left }))
            }
            t={t}
          />
        </aside>
        <section className="wiki-center">
          {bundle?.updating && (
            <div className="wiki-notice" role="status">
              {t("Wiki is updating. Showing the last published version.")}
            </div>
          )}
          {bundle &&
            (bundle.status === "unverified" ||
              bundle.status === "unversioned") && (
              <div className="wiki-notice" role="status">
                {t(
                  bundle.status === "unverified"
                    ? "Imported snapshot · not validated"
                    : "Unversioned Wiki · update it to start recording history.",
                )}
              </div>
            )}
          {revision && (
            <div className="wiki-notice">
              <History size={13} />
              {t("Viewing a saved version")}
              <button onClick={() => readVersion("")}>
                {t("Back to latest")}
              </button>
            </div>
          )}
          {error ? (
            <div className="wiki-empty" role="alert">
              <BookOpen size={30} />
              <h2>{t("Wiki unavailable")}</h2>
              <p>{error}</p>
              <button
                className="primary"
                onClick={() => setRefresh((n) => n + 1)}
              >
                {t("Retry")}
              </button>
            </div>
          ) : !bundle ? (
            <div className="wiki-empty" role="status">
              {t("Loading…")}
            </div>
          ) : !current ? (
            <div className="wiki-empty">
              <span className="wiki-empty-mark">
                <BookOpen size={34} />
              </span>
              <span className="wiki-eyebrow">{t("PROJECT KNOWLEDGE")}</span>
              <h2>{t("Your project, documented.")}</h2>
              <p>
                {t(
                  bundle.updating
                    ? "The first Wiki is being generated. Refresh after it is published."
                    : "Create a Wiki from the chat to explore business domains, flows and source evidence.",
                )}
              </p>
              <code>/wiki create</code>
              <small>
                {t("Use / → Wiki → Create Wiki in the project chat.")}
              </small>
            </div>
          ) : mode === "history" ? (
            <WikiHistory host={host} bundle={bundle} onVersion={readVersion} />
          ) : (
            <div
              className="wiki-reading-scroll"
              ref={scroll}
              style={{ scrollPaddingTop: headingInset }}
              onScroll={rememberScroll}
            >
              <div className="wiki-reading-page" ref={readingPage}>
                <div className="wiki-breadcrumb">
                  <BookOpen size={12} />
                  <span>{t("Documents")}</span>
                  <ChevronRight size={11} />
                  <span>{current.path}</span>
                </div>
                <div className="wiki-document-meta">
                  <span>
                    <ShieldCheck size={12} />
                    {t(
                      bundle.status === "published"
                        ? "Validated snapshot"
                        : "Project document",
                    )}
                  </span>
                  {version && (
                    <span title={version.revision_id}>
                      {formatDate(version.created_at, host.locale)}
                    </span>
                  )}
                </div>
                <article
                  ref={article}
                  className="wiki-article"
                  key={current.path}
                >
                  {mode === "read" ? (
                    <MarkdownMessage
                      t={t}
                      components={components}
                      intelligentUI={wikiUIConfig}
                    >
                      {renderedContent}
                    </MarkdownMessage>
                  ) : (
                    <>
                      <h1>{current.title}</h1>
                      <pre className="wiki-raw-source">{current.content}</pre>
                    </>
                  )}
                </article>
                <footer className="wiki-document-footer">
                  <BookOpen size={13} />
                  <span>{current.path}</span>
                  <span>
                    {t("{count} source references", { count: refs.length })}
                  </span>
                </footer>
              </div>
            </div>
          )}
        </section>
        <div
          className={
            "wiki-inspector-panel " + (drawer === "contents" ? "is-open" : "")
          }
        >
          <aside
            className="wiki-inspector"
            ref={inspector}
            aria-label={t("Contents")}
          >
            <section>
              <h2>
                <List size={13} />
                {t("On this page")}
              </h2>
              <nav className="wiki-toc">
                {headings.map((h) => (
                  <a
                    key={h.id}
                    data-anchor-id={`section:${h.id}`}
                    aria-current={
                      h.id === activeHeading ? "location" : undefined
                    }
                    style={{ paddingLeft: 10 + (h.level - 2) * 10 }}
                    href={"#" + h.id}
                    onClick={(event) => {
                      event.preventDefault();
                      open(current!.path, h.id);
                    }}
                  >
                    {h.text}
                  </a>
                ))}
                {headings.length === 0 && (
                  <p className="wiki-muted">{t("No sections in this view")}</p>
                )}
              </nav>
            </section>
            <details className="wiki-related-section">
              <summary>
                <h2>
                  <GitBranch size={13} />
                  {t("Related content")}
                  <span>{related.length}</span>
                  <ChevronRight className="wiki-disclosure-caret" size={12} />
                </h2>
              </summary>
              <div className="wiki-relations">
                {related.map(({ document, reason }) => (
                  <button
                    key={document.path}
                    onClick={() => open(document.path)}
                  >
                    <span>
                      {document.title}
                      <ArrowUpRight size={12} />
                    </span>
                    <small>{t(reason)}</small>
                  </button>
                ))}
                {!related.length && (
                  <p className="wiki-muted">{t("No linked documents")}</p>
                )}
              </div>
            </details>
            {refs.length > 0 && (
              <details className="wiki-reference-section">
                <summary>
                  <h2>
                    <CodeXml size={13} />
                    {t("Source evidence")}
                    <span>{refs.length}</span>
                    <ChevronRight className="wiki-disclosure-caret" size={12} />
                  </h2>
                </summary>
                <div className="wiki-reference-list">
                  {refs.map((ref) => (
                    <button
                      key={ref.path + ":" + ref.line}
                      title={ref.path}
                      onClick={() => setSource(ref)}
                    >
                      <span>
                        {ref.path.split("/").at(-1)}
                        {ref.line ? `:${ref.line}` : ""}
                      </span>
                      <ArrowUpRight size={11} />
                    </button>
                  ))}
                </div>
              </details>
            )}
            <div className="wiki-version-note">
              <Check size={12} />
              <span>
                {version ? version.revision_id : t("Local documents")}
              </span>
              {bundle?.state.source_sha && (
                <small>
                  {t("Source baseline")} · {bundle.state.source_sha.slice(0, 8)}
                  {bundle.state.source_dirty
                    ? " · " + t("Working changes included")
                    : ""}
                </small>
              )}
            </div>
          </aside>
          <PanelResizeHandle
            side="right"
            width={widths.right}
            minWidth={wikiSidebarLimits.min}
            maxWidth={rightMaximum}
            defaultWidth={defaultWikiWidths.right}
            onResize={(right) =>
              setSidebarWidths((previous) => ({ ...previous, right }))
            }
            t={t}
          />
        </div>
      </div>
      {current && (
        <section className="wiki-print-document">
          <header>
            {[bundle?.project_name, current.path].filter(Boolean).join(" · ")}
          </header>
          <MarkdownMessage t={t} components={printComponents}>
            {current.content}
          </MarkdownMessage>
        </section>
      )}
      {questionAccess &&
        questions.conversations.map((item, index) => (
          <WikiQuestionWindow
            key={index}
            host={host}
            open={questions.open && questions.selected === index}
            initialChatID={item.initial}
            document={current}
            revision={bundle?.revision?.revision_id || ""}
            components={questionComponents}
            conversationPicker={
              questions.conversations.length > 1 && (
                <CustomSelect
                  iconOnly
                  label={t("Choose conversation")}
                  value={String(questions.selected)}
                  options={questions.conversations.map((entry, i) => ({
                    value: String(i),
                    label:
                      entry.title ||
                      (entry.id
                        ? `Wiki · ${entry.id.slice(0, 12)}`
                        : t("New conversation")),
                  }))}
                  onChange={(selected) =>
                    setQuestions((previous) => ({
                      ...previous,
                      selected: Number(selected),
                    }))
                  }
                />
              )
            }
            onClose={() =>
              setQuestions((previous) =>
                previous.selected === index
                  ? { ...previous, open: false }
                  : previous,
              )
            }
            onChatChange={(id, title) =>
              setQuestions((previous) => {
                const entry = previous.conversations[index];
                if (!entry || (entry.id === id && entry.title === title))
                  return previous;
                return {
                  ...previous,
                  conversations: previous.conversations.map((entry, i) =>
                    i === index ? { ...entry, id, title } : entry,
                  ),
                };
              })
            }
          />
        ))}
      {source && bundle && (
        <SourceViewer
          host={host}
          reference={source}
          onClose={() => setSource(null)}
        />
      )}
    </main>
  );
}
function decodeHash() {
  try {
    return decodeURIComponent(location.hash.slice(1));
  } catch {
    return "";
  }
}
function formatDate(value: string, locale: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? value
    : date.toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
}

function SourceViewer({
  host,
  reference,
  onClose,
}: {
  host: WikiHost;
  reference: SourceRef;
  onClose: () => void;
}) {
  const [file, setFile] = useState<ProjectFile | null>(null),
    [error, setError] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    dialog.current?.showModal();
    return () => previous?.focus();
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    setFile(null);
    setError("");
    void host
      .source(reference, controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) setFile(value);
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(e.message);
      });
    return () => controller.abort();
  }, [host.source, reference]);
  return (
    <dialog
      className="wiki-source-dialog"
      ref={dialog}
      onCancel={onClose}
      aria-label={host.t("Source evidence")}
    >
      <div className="wiki-source-header">
        <CodeXml size={15} />
        <strong>
          {reference.path}
          {reference.line ? `:${reference.line}` : ""}
        </strong>
        <button className="icon" aria-label={host.t("Close")} onClick={onClose}>
          <X size={17} />
        </button>
      </div>
      <p className="wiki-source-notice">
        {host.t(
          "Current source file. It may differ from the Wiki source baseline.",
        )}
      </p>
      <div className="file-preview-scroll">
        {error ? (
          <p role="alert">{error}</p>
        ) : !file ? (
          <p role="status">{host.t("Loading…")}</p>
        ) : file.kind !== "text" ? (
          <p>{host.t("Text preview unavailable")}</p>
        ) : (
          <>
            {file.truncated && <p>{host.t("File preview is truncated")}</p>}
            <PlainFileSource
              contents={file.content || ""}
              line={reference.line}
            />
          </>
        )}
      </div>
    </dialog>
  );
}
function WikiHistory({
  host,
  bundle,
  onVersion,
}: {
  host: WikiHost;
  bundle: WikiBundle;
  onVersion: (revision: string) => void;
}) {
  const { t } = host;
  const diffOptions = useCodeThemeOptions(
    useMemo(() => ({ diffStyle: "unified" as const }), []),
  );
  const [older, setOlder] = useState(bundle.revisions[1]?.revision_id || "");
  const [newer, setNewer] = useState(bundle.revisions[0]?.revision_id || "");
  const [comparison, setComparison] = useState<[WikiBundle, WikiBundle] | null>(
    null,
  );
  const [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const [file, setFile] = useState("");
  const [compare, setCompare] = useState(0);
  useEffect(() => {
    const valid = !!(compare && older && newer && older !== newer);
    setBusy(valid);
    setError("");
    setComparison(null);
    setFile("");
    if (!valid) return;
    const controller = new AbortController();
    void Promise.all([
      host.read(older, controller.signal),
      host.read(newer, controller.signal),
    ])
      .then((value) => {
        if (!controller.signal.aborted) {
          setComparison(value);
          setFile(changedDocuments(...value)[0]?.path || "");
        }
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(e.message);
      })
      .finally(() => {
        if (!controller.signal.aborted) setBusy(false);
      });
    return () => controller.abort();
  }, [compare, older, newer, host.read]);
  const changes = useMemo(
    () => (comparison ? changedDocuments(...comparison) : []),
    [comparison],
  );
  const graph = useMemo(
    () => (comparison ? graphChanges(...comparison) : []),
    [comparison],
  );
  const selected = changes.find((d) => d.path === file);
  // MultiFileDiff 按文件对象身份缓存解析结果；纯主题/字号更新不应重新解析差异。
  const diffFiles = useMemo(
    () => ({
      oldFile: { name: selected?.path || "", contents: selected?.before?.content || "" },
      newFile: { name: selected?.path || "", contents: selected?.after?.content || "" },
    }),
    [selected],
  );
  const reading = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const scroller = reading.current;
    if (!scroller) return;
    return protectTypographyScroll(scroller, () => false, () => scroller.isConnected, selected ? sourceScrollAnchors(scroller) : undefined);
  }, [selected?.path, comparison]);
  const revisionOptions = bundle.revisions.map(({ revision_id }) => ({
    value: revision_id,
    label: revision_id,
  }));
  return (
    <div className="wiki-reading-scroll" ref={reading}>
      <div className="wiki-history-page">
        <span className="wiki-eyebrow">{t("PROJECT KNOWLEDGE")}</span>
        <h1>{t("Version history")}</h1>
        <p className="wiki-muted">
          {t("Saved Wiki snapshots, independent of source commits.")}
        </p>
        {bundle.history_incomplete && (
          <p className="wiki-notice" role="status">
            {t(
              "Wiki history is incomplete. Some saved versions are unavailable.",
            )}
          </p>
        )}
        {!bundle.revisions.length && !bundle.history_incomplete && (
          <p className="wiki-notice">
            {t(
              "No saved versions yet. Update the Wiki to begin recording history.",
            )}
          </p>
        )}
        <div className="wiki-revision-list">
          {bundle.revisions.map((r, index) => (
            <div key={r.revision_id} data-anchor-id={`revision:${r.revision_id}`} className="wiki-revision">
              <span className="wiki-revision-marker">
                <History size={14} />
              </span>
              <div>
                <div className="wiki-revision-heading">
                  <strong>{formatDate(r.created_at, host.locale)}</strong>
                  <span className="wiki-tag">
                    {t(
                      r.kind === "import"
                        ? "Imported"
                        : r.kind === "create"
                          ? "Created"
                          : r.kind === "revise"
                            ? "Revised"
                            : r.kind === "regenerate"
                              ? "Regenerated"
                              : "Updated",
                    )}
                  </span>
                  {index === 0 && (
                    <span className="wiki-tag current">{t("Latest")}</span>
                  )}
                </div>
                <p>{r.summary || r.revision_id}</p>
                <small>
                  <code>{r.revision_id}</code> · {t("Source baseline")}{" "}
                  {r.source_sha?.slice(0, 8)}
                  {r.source_dirty ? " · " + t("Working changes included") : ""}
                </small>
                {r.validation !== "passed" && (
                  <small className="wiki-unverified">
                    {t("Imported snapshot · not validated")}
                  </small>
                )}
                {r.revision_context && (
                  <RevisionRequestsHistory
                    revisionContext={r.revision_context}
                    host={host}
                  />
                )}
              </div>
              <button
                className="wiki-text-button"
                onClick={() => onVersion(index === 0 ? "" : r.revision_id)}
              >
                {t("Read")}
                <ArrowUpRight size={12} />
              </button>
            </div>
          ))}
        </div>
        {bundle.revisions.length > 1 && (
          <section className="wiki-comparison">
            <h2>{t("Compare versions")}</h2>
            <div className="wiki-compare-controls">
              <div className="wiki-compare-field">
                <span aria-hidden="true">{t("From")}</span>
                <CustomSelect
                  label={t("From")}
                  value={older}
                  options={revisionOptions}
                  onChange={(value) => {
                    setOlder(value);
                    setComparison(null);
                  }}
                />
              </div>
              <ChevronRight size={16} aria-hidden="true" />
              <div className="wiki-compare-field">
                <span aria-hidden="true">{t("To")}</span>
                <CustomSelect
                  label={t("To")}
                  value={newer}
                  options={revisionOptions}
                  onChange={(value) => {
                    setNewer(value);
                    setComparison(null);
                  }}
                />
              </div>
              <button
                className="primary"
                disabled={!older || !newer || older === newer || busy}
                onClick={() => setCompare((n) => n + 1)}
              >
                {t(busy ? "Loading…" : "Compare")}
              </button>
            </div>
            {error && <p role="alert">{error}</p>}
            {comparison && (
              <>
                <details className="wiki-change-summary">
                  <summary>{t("Update summary")}</summary>
                  <MarkdownMessage t={t}>
                    {comparison[1].changes || t("No update summary")}
                  </MarkdownMessage>
                </details>
                <div className="wiki-diff-title">
                  <span>
                    {t("{count} changed documents", { count: changes.length })}
                  </span>
                  {changes.length > 0 && (
                    <CustomSelect
                      label={t("Changed document")}
                      value={file}
                      onChange={setFile}
                      options={changes.map((d) => ({
                        value: d.path,
                        label: `${t(d.kind)} · ${d.path}`,
                      }))}
                    />
                  )}
                </div>
                {selected && (
                  <RenderBoundary
                    fallback={
                      <div className="wiki-raw-comparison">
                        <pre>{selected.before?.content}</pre>
                        <pre>{selected.after?.content}</pre>
                      </div>
                    }
                  >
                    <MultiFileDiff
                      key={file + older + newer}
                      oldFile={diffFiles.oldFile}
                      newFile={diffFiles.newFile}
                      options={diffOptions}
                      disableWorkerPool
                    />
                  </RenderBoundary>
                )}
                <details className="wiki-graph-changes">
                  <summary>
                    {t("{count} graph changes", { count: graph.length })}
                  </summary>
                  {graph.map((e) => (
                    <p key={e.id}>
                      <span className="wiki-tag">{t(e.kind)}</span>
                      {e.name}
                      <code>{e.id}</code>
                    </p>
                  ))}
                </details>
              </>
            )}
          </section>
        )}
      </div>
    </div>
  );
}

function RevisionRequestsHistory({
  revisionContext,
  host,
}: {
  revisionContext: RevisionContext;
  host: WikiHost;
}) {
  const { t } = host;
  return (
    <details className="wiki-revision-requests">
      <summary>
        {t("Revision requests and results")}
        <span className="wiki-tag">{revisionContext.requests.length}</span>
      </summary>
      <small>
        {t("Revision task ID")} · <code>{revisionContext.id}</code>
      </small>
      {revisionContext.previous_revision_id && (
        <small>
          {t("Previous revision in this task")} ·{" "}
          <code>{revisionContext.previous_revision_id}</code>
        </small>
      )}
      <ol>
        {revisionContext.requests.map((request, index) => (
          <li key={index}>
            <div className="wiki-revision-requests-heading">
              <strong>{t("Request {number}", { number: index + 1 })}</strong>
              <span className="wiki-tag">
                {t(revisionRequestStatus(request.status))}
              </span>
            </div>
            {request.context && (
              <div className="wiki-revision-requests-context">
                <small>{t("Clarification context")}</small>
                <p>{request.context}</p>
              </div>
            )}
            <blockquote>{request.text}</blockquote>
            {(request.received_at || request.message_ref) && (
              <small>
                {request.received_at
                  ? formatDate(request.received_at, host.locale)
                  : ""}
                {request.message_ref ? " · " + request.message_ref : ""}
              </small>
            )}
            <p className="wiki-revision-requests-resolution">
              {request.resolution}
            </p>
            {!!request.files?.length && (
              <small>
                {t("Affected documents")} · {request.files.join(", ")}
              </small>
            )}
          </li>
        ))}
      </ol>
    </details>
  );
}
