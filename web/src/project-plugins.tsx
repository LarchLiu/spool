import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { BookOpen, Columns3, ExternalLink } from "lucide-react";
import { appURL } from "./app-path";
import { isDesktopChat } from "./runtime";
import type { ProjectPluginDescriptor } from "./project-plugin";
import type { Translator } from "./i18n";
import { wikiPlugin } from "./wiki/manifest";

// The host owns discovery and containers. Modules supply a static descriptor,
// never inject code or state into the chat application.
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
];
const icons = { "book-open": BookOpen, columns: Columns3 };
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
  return (
    <>
      {projectPlugins.map((app) => {
        const href = projectPluginURL(app, project, account, server);
        const target = projectPluginWindowName(app, project, account);
        const label = t(app.openLabel, { project: name });
        const Icon = icons[app.icon];
        return (
          <span className="project-plugin-action" key={app.id}>
            <a
              className="project-plugin icon"
              href={disabled ? undefined : href}
              target={target}
              aria-disabled={disabled}
              aria-label={label}
              title={label}
              onClick={(event) => {
                event.preventDefault();
                if (disabled) return;
                if (isDesktopChat()) {
                  location.assign(
                    desktopProjectPluginURL(app, project, account),
                  );
                } else {
                  const page = window.open(href, target);
                  setBlocked(
                    page ? null : { href, anchor: event.currentTarget },
                  );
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
              <Icon size={14} />
            </a>
            {!disabled && blocked?.href === href && (
              <BlockedPluginLink
                href={href}
                anchor={blocked.anchor}
                label={t(app.fallbackLabel)}
                onClose={dismissFallback}
              />
            )}
          </span>
        );
      })}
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
