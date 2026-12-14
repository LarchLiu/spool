import { memo, useEffect, useMemo, useState, type ReactNode } from "react";
import { Check, Copy, CircleAlert, Split } from "lucide-react";
import type { Translator } from "./i18n.js";
import type { Locale } from "./preferences.js";
import { copyMessageText } from "./copy-text.js";
import { localTimeZone, minuteClock, useClockLabel } from "./ui-clock.js";
export { copyMessageText } from "./copy-text.js";

type TimeStyle = "calendar" | "full" | "today" | "this-year" | "other-year";
const formatters = new Map<string, Intl.DateTimeFormat>();
let formatterZone: string;

function formatter(locale: Locale, style: TimeStyle, timeZone: string) {
  if (timeZone !== formatterZone) {
    formatters.clear();
    formatterZone = timeZone;
  }
  const key = `${locale}:${style}`;
  let value = formatters.get(key);
  if (!value) {
    const options: Intl.DateTimeFormatOptions = style === "calendar" ? {
      calendar: "gregory", year: "numeric", month: "numeric", day: "numeric",
    } : style === "full" ? {
      year: "numeric", month: "numeric", day: "numeric",
      hour: "numeric", minute: "numeric", second: "numeric",
    } : {
      year: style === "other-year" ? "numeric" : undefined,
      month: style === "today" ? undefined : "2-digit",
      day: style === "today" ? undefined : "2-digit",
      hour: "2-digit", minute: "2-digit",
    };
    value = new Intl.DateTimeFormat(locale, { ...options, timeZone, hour12: false });
    formatters.set(key, value);
  }
  return value;
}

function messageDate(timestamp: number | undefined) {
  if (!timestamp || timestamp < 0) return null;
  const date = new Date(timestamp);
  return Number.isFinite(date.getTime()) ? date : null;
}

function absoluteTime(date: Date, locale: Locale, zone: string) {
  return { dateTime: date.toISOString(), title: formatter(locale, "full", zone).format(date) };
}

export function absoluteMessageTime(timestamp: number | undefined, locale: Locale, zone: string) {
  const date = messageDate(timestamp);
  return date && absoluteTime(date, locale, zone);
}

function calendarDate(date: Date, zone: string) {
  const parts = formatter("en", "calendar", zone).formatToParts(date);
  return {
    year: parts.find(part => part.type === "year")?.value,
    day: parts.map(part => part.value).join(""),
  };
}

function formatMessageTime(timestamp: number | undefined, locale: Locale, today: CalendarDay) {
  const date = messageDate(timestamp);
  if (!date) return null;
  const { zone, year, day } = today;
  const message = calendarDate(date, zone);
  return {
    ...absoluteTime(date, locale, zone),
    label: formatter(locale, message.year !== year ? "other-year" : message.day === day ? "today" : "this-year", zone).format(date),
  };
}

type CalendarDay = ReturnType<typeof calendarDate> & { zone: string };
let checkedMinute: number | undefined;
let currentDay: CalendarDay | undefined;

function localCalendarDay(now: number): CalendarDay {
  const zone = localTimeZone(now);
  const minute = Math.floor(now / 60_000);
  if (currentDay && checkedMinute === minute && currentDay.zone === zone) return currentDay;
  const date = calendarDate(new Date(now), zone);
  checkedMinute = minute;
  if (!currentDay || currentDay.zone !== zone || currentDay.day !== date.day) {
    currentDay = { ...date, zone };
  }
  return currentDay;
}

export function messageTime(timestamp: number | undefined, locale: Locale, now = Date.now(), zone = localTimeZone(now)) {
  return formatMessageTime(timestamp, locale, { ...calendarDate(new Date(now), zone), zone });
}

export function useMessageTime(timestamp: number | undefined, locale: Locale) {
  const today = useClockLabel(minuteClock, now => timestamp ? localCalendarDay(now) : null, !!timestamp);
  return useMemo(() => today && formatMessageTime(timestamp, locale, today), [timestamp, locale, today]);
}

export const MessageTimestamp = memo(function MessageTimestamp({ timestamp, locale }: { timestamp?: number; locale: Locale }) {
  const time = useMessageTime(timestamp, locale);
  return time && <time dateTime={time.dateTime} title={time.title}>{time.label}</time>;
});

export function MessageFooter({
  role,
  author,
  text,
  timestamp,
  locale = "en",
  leading,
  onFork,
  forkDisabled,
  forkMode,
  t,
}: {
  role: "user" | "assistant";
  author?: string;
  text: string;
  timestamp?: number;
  locale?: Locale;
  leading?: ReactNode;
  onFork?: () => void;
  forkDisabled?: boolean;
  forkMode?: "reply" | "session";
  t: Translator;
}) {
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">(
    "idle",
  );
  useEffect(() => {
    if (copyState === "idle") return;
    const timeout = setTimeout(() => setCopyState("idle"), 2000);
    return () => clearTimeout(timeout);
  }, [copyState]);
  const timeLabel = timestamp ? <MessageTimestamp timestamp={timestamp} locale={locale} /> : null;
  const copyLabel = t(
    copyState === "copied"
      ? "Message copied"
      : copyState === "failed"
        ? "Could not copy message"
        : "Copy message",
  );
  const Icon =
    copyState === "copied"
      ? Check
      : copyState === "failed"
        ? CircleAlert
        : Copy;
  return (
    <div className={`message-footer message-footer-${role}`}>
      {leading}
      {role === "user" && author && (
        <span className="message-author">{author}</span>
      )}
      {role === "user" && timeLabel}
      <button
        type="button"
        className="message-copy"
        aria-label={copyLabel}
        title={copyLabel}
        disabled={!text}
        onClick={async () => {
          try {
            await copyMessageText(text);
            setCopyState("copied");
          } catch {
            setCopyState("failed");
          }
        }}
      >
        <Icon size={13} aria-hidden="true" />
      </button>
      {role === "assistant" && onFork && (
        <button
          type="button"
          className="message-fork"
          aria-label={t(forkMode === "session" ? "Fork conversation" : "Fork from here")}
          title={t(forkMode === "session" ? "Fork conversation" : "Fork from here")}
          disabled={forkDisabled}
          onClick={onFork}
        >
          <Split size={13} aria-hidden="true" />
        </button>
      )}
      {role === "assistant" && timeLabel}
      <span className="message-copy-status" role="status">
        {copyState !== "idle" ? copyLabel : ""}
      </span>
    </div>
  );
}
