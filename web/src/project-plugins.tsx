import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import {
  AudioLines,
  BookOpen,
  Columns3,
  ExternalLink,
  LayoutGrid,
  Pause,
} from "lucide-react";
import {
  meetingIndicatorState,
  type LocalMeetingState,
} from "./meetings-model";
import { appURL } from "./app-path";
import { isDesktopChat } from "./runtime";
import type { ProjectPluginDescriptor } from "./project-plugin";
import type { Translator } from "./i18n";
import { wikiPlugin } from "./wiki/manifest";

// The host owns discovery and containers. Modules supply a static descriptor,
// never inject code or state into the chat application.
const meetingsPlugin: ProjectPluginDescriptor = {
  id: "meetings",
  label: "meetings.title",
  openLabel: "meetings.openProject",
  fallbackLabel: "meetings.open",
  page: "meetings.html",
  icon: "audio-lines",
};
export const projectPlugins: readonly ProjectPluginDescriptor[] = [
  wikiPlugin,
  {
    id: "kanban",
    label: "Kanban",
    openLabel: "Open Kanban for {project}",
    fallbackLabel: "Open Kanban",
    page: "kanban.html",
    icon: "columns",
  },
  meetingsPlugin,
];
const icons = {
  "book-open": BookOpen,
  columns: Columns3,
  "audio-lines": AudioLines,
};

export function MeetingIndicator({
  state,
  project,
  account,
  t,
}: {
  state?: LocalMeetingState;
  project: string;
  account: string;
  t: Translator;
}) {
  const current = meetingIndicatorState(state, project);
  if (!current || !account) return null;
  const paused = current.status === "paused";
  const label = t(
    paused ? "meetings.returnPaused" : "meetings.returnRecording",
  );
  const openMeeting = () =>
    location.assign(
      desktopProjectPluginURL(meetingsPlugin, project, account, current.id),
    );
  return (
    <button
      type="button"
      className="meeting-indicator"
      aria-label={label}
      title={label}
      onClick={openMeeting}
      onAuxClick={(event) => {
        if (event.button !== 1) return;
        event.preventDefault();
        openMeeting();
      }}
    >
      {paused ? (
        <Pause
          size={11}
          fill="currentColor"
          strokeWidth={0}
          aria-hidden="true"
        />
      ) : (
        <i aria-hidden="true" />
      )}
    </button>
  );
}
export function projectPluginURL(
  app: (typeof projectPlugins)[number],
  project: string,
  account: string,
  server: string,
  conversation?: string,
) {
  const query = new URLSearchParams({ project, account, server });
  if (conversation) query.set("conversation", conversation);
  return appURL("/" + app.page) + "?" + query;
}
export function desktopProjectPluginURL(
  app: ProjectPluginDescriptor,
  project: string,
  account: string,
  conversation?: string,
) {
  const query = new URLSearchParams({ plugin: app.id, project, account });
  if (conversation) query.set("conversation", conversation);
  return "/__desktop/project-plugin?" + query;
}
export function projectPluginWindowName(
  app: ProjectPluginDescriptor,
  project: string,
  account: string,
) {
  const server = encodeURIComponent(location.origin + appURL("/"));
  return `spool-${app.id}-${server}-${account}-${project}`;
}
export function ProjectPluginActions({
  project,
  name,
  account,
  server,
  disabled,
  t,
}: {
  project: string;
  name: string;
  account: string;
  server: string;
  disabled: boolean;
  t: Translator;
}) {
  const [blocked, setBlocked] = useState<{
    href: string;
    anchor: HTMLAnchorElement;
  } | null>(null);
  const dismissFallback = useCallback(() => setBlocked(null), []);
  const menu = useRef<HTMLDetailsElement>(null);
  const menuLabel = t("meetings.projectApps");
  useEffect(() => {
    const dismissOutside = (event: PointerEvent | FocusEvent) => {
      const currentMenu = menu.current;
      if (
        currentMenu &&
        currentMenu.open &&
        !currentMenu.contains(event.target as Node) &&
        !blocked
      ) {
        currentMenu.open = false;
      }
    };
    document.addEventListener("pointerdown", dismissOutside);
    document.addEventListener("focusin", dismissOutside);
    return () => {
      document.removeEventListener("pointerdown", dismissOutside);
      document.removeEventListener("focusin", dismissOutside);
    };
  }, [blocked]);
  const links = (compact: boolean) =>
    projectPlugins.map((app) => {
      const href = projectPluginURL(app, project, account, server);
      const target = projectPluginWindowName(app, project, account);
      const label = t(app.openLabel, { project: name });
      const Icon = icons[app.icon];
      return (
        <span className="project-plugin-action" key={app.id}>
          <a
            className={
              compact ? "project-plugin-menu-link" : "project-plugin icon"
            }
            href={disabled ? undefined : href}
            target={target}
            aria-disabled={disabled}
            aria-label={label}
            title={label}
            onClick={(event) => {
              event.preventDefault();
              if (disabled) return;
              if (isDesktopChat()) {
                if (compact && menu.current) {
                  menu.current.open = false;
                }
                location.assign(desktopProjectPluginURL(app, project, account));
              } else {
                const page = window.open(href, target);
                if (page && compact && menu.current) {
                  menu.current.open = false;
                }
                setBlocked(page ? null : { href, anchor: event.currentTarget });
                if (page) {
                  try {
                    page.opener = null;
                    page.focus();
                  } catch {
                    /* browser owns focus */
                  }
                }
              }
            }}
          >
            <Icon size={14} aria-hidden="true" />
            {compact && t(app.label)}
          </a>
          {!disabled &&
            blocked?.anchor.classList.contains(
              compact ? "project-plugin-menu-link" : "project-plugin",
            ) &&
            blocked.href === href && (
              <BlockedPluginLink
                href={href}
                anchor={blocked.anchor}
                label={t(app.fallbackLabel)}
                onClose={dismissFallback}
              />
            )}
        </span>
      );
    });
  return (
    <>
      <div className="project-plugin-links">{links(false)}</div>
      <details
        className="project-plugin-menu"
        ref={menu}
        onKeyDown={(event) => {
          if (event.key !== "Escape" || !event.currentTarget.open) return;
          event.stopPropagation();
          event.currentTarget.open = false;
          event.currentTarget.querySelector("summary")?.focus();
        }}
      >
        <summary
          className="project-plugin-trigger icon"
          aria-label={menuLabel}
          title={menuLabel}
        >
          <LayoutGrid size={14} aria-hidden="true" />
        </summary>
        <div className="project-plugin-menu-links">{links(true)}</div>
      </details>
    </>
  );
}

function BlockedPluginLink({
  href,
  anchor,
  label,
  onClose,
}: {
  href: string;
  anchor: HTMLAnchorElement;
  label: string;
  onClose: () => void;
}) {
  const link = useRef<HTMLAnchorElement>(null);
  useLayoutEffect(() => {
    const element = link.current;
    if (!element) return;
    const origin = anchor.getBoundingClientRect();
    const { width, height } = element.getBoundingClientRect();
    const top = origin.bottom + 4;
    element.style.left = `${Math.max(8, Math.min(origin.right - width, innerWidth - width - 8))}px`;
    element.style.top = `${Math.max(8, top + height <= innerHeight - 8 ? top : origin.top - height - 4)}px`;
    element.focus({ preventScroll: true });
    const dismissOutside = (event: PointerEvent) => {
      if (
        event.target !== element &&
        !element.contains(event.target as Node) &&
        !anchor.contains(event.target as Node)
      )
        onClose();
    };
    document.addEventListener("pointerdown", dismissOutside);
    window.addEventListener("scroll", onClose, true);
    window.addEventListener("resize", onClose);
    return () => {
      document.removeEventListener("pointerdown", dismissOutside);
      window.removeEventListener("scroll", onClose, true);
      window.removeEventListener("resize", onClose);
    };
  }, [anchor, onClose]);

  // The project row's actions fade away outside hover/keyboard focus and its
  // scrolling sidebar can clip children. Keep the recovery link above both.
  return createPortal(
    <a
      ref={link}
      className="project-plugin-fallback"
      style={{ position: "fixed", right: "auto", zIndex: 100 }}
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      onClick={onClose}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          onClose();
          anchor.focus({ preventScroll: true });
        }
      }}
    >
      <ExternalLink size={12} aria-hidden="true" />
      {label}
    </a>,
    document.body,
  );
}
