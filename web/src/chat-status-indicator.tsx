import type { Translator } from "./i18n";

export function ChatStatusIndicator({ t }: { t: Translator }) {
  return (
    <div
      className="chat-status-grid-beat"
      role="status"
      aria-label={t("Working")}
    >
      {Array.from({ length: 9 }, (_, index) => (
        <span key={index} aria-hidden="true" />
      ))}
    </div>
  );
}
