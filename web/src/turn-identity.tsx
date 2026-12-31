import { Bot, ChevronDown, ChevronUp, Settings2 } from "lucide-react";
import { AgentIcon } from "./agent-icon";
import { agentName } from "./agent-presentation";
import { userName } from "./user-name";
import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import { createPortal } from "react-dom";
import type { AvatarIdentity } from "./avatar.js";
import { AvatarStack, UserAvatar } from "./user-avatar.js";
import { turnOperator } from "./chat-state.js";
import { MessageTimestamp } from "./message-footer.js";
import type { Chat, Turn } from "./types.js";
import type { MessageKey, Translator } from "./i18n.js";
import type { Locale } from "./preferences.js";

export function ChatOperatorAvatars({
  chat,
  resolve,
}: {
  chat: Chat;
  resolve: (id: string) => AvatarIdentity;
}) {
  const people = useMemo(
    () => chat.participants?.map((person) => resolve(person.id)) || [],
    [chat.participants, resolve],
  );
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const popup = useRef<HTMLDivElement>(null);
  const hovered = useRef(false);
  const closeTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const [open, setOpen] = useState(false);
  const [position, setPosition] = useState<{ left: number; top: number }>();

  function cancelClose() {
    clearTimeout(closeTimer.current);
  }
  function show() {
    cancelClose();
    setOpen(true);
  }
  function hide() {
    cancelClose();
    setOpen(false);
  }
  function leave() {
    cancelClose();
    // Leave enough time to cross the gap between the stack and its portal.
    closeTimer.current = setTimeout(() => {
      if (!hovered.current && document.activeElement !== trigger.current)
        setOpen(false);
    }, 150);
  }
  function enter(event: ReactPointerEvent) {
    if (event.pointerType === "touch") return;
    hovered.current = true;
    show();
  }
  function exit(event: ReactPointerEvent) {
    if (event.pointerType === "touch") return;
    hovered.current = false;
    leave();
  }

  useEffect(() => () => cancelClose(), []);
  useLayoutEffect(() => {
    if (!open || !trigger.current || !popup.current) return;
    const anchor = trigger.current.getBoundingClientRect();
    const panel = popup.current.getBoundingClientRect();
    const edge = 8;
    const above = anchor.top - panel.height - 6;
    const top = above >= edge ? above : anchor.bottom + 6;
    setPosition({
      left: Math.max(
        edge,
        Math.min(anchor.left, window.innerWidth - panel.width - edge),
      ),
      top: Math.max(
        edge,
        Math.min(top, window.innerHeight - panel.height - edge),
      ),
    });
  }, [open, people]);
  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => {
      if (
        !trigger.current?.contains(event.target as Node) &&
        !popup.current?.contains(event.target as Node)
      )
        hide();
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        hide();
      }
    };
    const scroll = (event: Event) => {
      if (!popup.current?.contains(event.target as Node)) hide();
    };
    document.addEventListener("pointerdown", outside);
    document.addEventListener("keydown", escape);
    document.addEventListener("scroll", scroll, true);
    window.addEventListener("resize", hide);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("keydown", escape);
      document.removeEventListener("scroll", scroll, true);
      window.removeEventListener("resize", hide);
    };
  }, [open]);

  if (!people.length) return null;
  const names = people.map((person) => userName(person)).join(", ");
  return (
    <>
      <button
        ref={trigger}
        type="button"
        className="chat-operators"
        aria-label={names}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-describedby={open ? id : undefined}
        onPointerEnter={enter}
        onPointerLeave={exit}
        onFocus={show}
        onBlur={leave}
        onClick={show}
      >
        <AvatarStack people={people} showTitles={false} />
      </button>
      {open &&
        createPortal(
          <div
            ref={popup}
            id={id}
            role="tooltip"
            className="chat-operator-popover"
            style={{ ...position, visibility: position ? "visible" : "hidden" }}
            onPointerEnter={enter}
            onPointerLeave={exit}
          >
            <ChatOperatorList people={people} />
          </div>,
          document.body,
        )}
    </>
  );
}

export function ChatOperatorList({ people }: { people: AvatarIdentity[] }) {
  return (
    <ul className="chat-operator-list">
      {people.map((person) => (
        <li key={person.id}>
          <UserAvatar person={person} size={28} />
          <span>{userName(person)}</span>
        </li>
      ))}
    </ul>
  );
}

export function TurnOperatorAvatar({ person }: { person?: AvatarIdentity }) {
  if (!person) return null;
  return (
    <span
      className="turn-operator-avatar"
      role="img"
      aria-label={userName(person)}
      title={userName(person)}
    >
      <UserAvatar person={person} size={28} />
    </span>
  );
}

export function TurnActions({
  chat,
  turn,
  locale,
  t,
  resolve,
}: {
  chat: Chat;
  turn: Turn;
  locale: Locale;
  t: Translator;
  resolve?: (id: string) => AvatarIdentity;
}) {
  const listId = useId();
  const identity = `${chat.id}/${turn.render_key || turn.id}`;
  const [expandedIdentity, setExpandedIdentity] = useState<string>();
  const expanded = expandedIdentity === identity;
  const actions = turn.actions || [];
  const hiddenCount = Math.max(0, actions.length - 5);
  if (!actions.length) return null;
  return (
    <div className="turn-actions-container">
      {hiddenCount > 0 && (
        <button
          type="button"
          className="turn-actions-toggle"
          aria-controls={listId}
          aria-expanded={expanded}
          onClick={() => setExpandedIdentity(expanded ? undefined : identity)}
        >
          {expanded ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
          {expanded ? t("Show less") : `${t("Show more")} (${hiddenCount})`}
        </button>
      )}
      <ul id={listId} className="turn-actions">
        {(expanded ? actions : actions.slice(-5)).map((action) => {
          const person = turnOperator(
            chat,
            { ...turn, user_id: action.user_id },
            null,
            resolve,
          );
          const name = person ? userName(person) : action.user_id;
          const kind: string = action.kind;
          // Automation is the decision maker; user_id remains its authorized account,
          // not evidence that the person manually clicked an approval button.
          const automatedLabel =
            action.source === "work_turn"
              ? t("Automatically confirmed by work authorization (authorized account: {name})", { name })
              : action.source === "policy"
              ? t(
                  (kind === "deny"
                    ? "Denied by settings (authorized account: {name})"
                    : "Automatically confirmed by settings (authorized account: {name})") as MessageKey,
                  { name },
                )
              : action.source === "agent"
                ? t(
                    (kind === "review_handoff"
                      ? "Handed off to human review by parent agent {agent} (authorized account: {name})"
                      : kind === "approve"
                        ? "Approved by parent agent {agent} (authorized account: {name})"
                        : kind === "deny"
                          ? "Denied by parent agent {agent} (authorized account: {name})"
                          : "Reviewed by parent agent {agent} (authorized account: {name})") as MessageKey,
                    { name, agent: agentName(action.agent || "") },
                  )
                : undefined;
          const label =
            automatedLabel ??
            (action.kind === "stop"
              ? t("Stopped by {name}", {
                  name: person ? userName(person) : action.user_id,
                })
              : action.kind === "respond"
                ? t("Answered by {name}", {
                    name: person ? userName(person) : action.user_id,
                  })
                : action.kind === "cancel"
                  ? t("Cancelled by {name}", {
                      name: person ? userName(person) : action.user_id,
                    })
                  : action.kind === "approve"
                    ? t("Approved by {name}", {
                        name: person ? userName(person) : action.user_id,
                      })
                    : t("Denied by {name}", {
                        name: person ? userName(person) : action.user_id,
                      }));
          return (
            <li key={action.id}>
              {action.source === "policy" || action.source === "work_turn" ? (
                <Settings2 size={18} aria-hidden="true" />
              ) : action.source === "agent" ? (
                action.agent ? (
                  <AgentIcon backend={action.agent} size={18} decorative />
                ) : (
                  <Bot size={18} aria-hidden="true" />
                )
              ) : (
                person && <UserAvatar person={person} size={18} />
              )}
              <span className="turn-action-description">
                {label}
                {action.summary && <> · {action.summary}</>}
                <MessageTimestamp
                  timestamp={action.created_at}
                  locale={locale}
                />
              </span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
