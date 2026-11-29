import { useEffect, useRef, useState, type FormEvent } from "react";
import { ArrowUp, X } from "lucide-react";
import { api, setCSRF } from "../api";
import type { Translator } from "../i18n";
import { LoginStory } from "../login-story";

export function WikiLoginDialog({
  t,
  onSignedIn,
  onClose,
}: {
  t: Translator;
  onSignedIn: () => void;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const username = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController | null>(null);
  const [posting, setPosting] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    dialog.current?.showModal();
    username.current?.focus();
    return () => request.current?.abort();
  }, []);

  function close() {
    dialog.current?.close();
    onClose();
  }

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (request.current) return;
    const form = new FormData(event.currentTarget);
    const controller = new AbortController();
    request.current = controller;
    setPosting(true);
    setError("");
    try {
      const identity = await api<{ csrf: string }>(
        "/login",
        { username: form.get("username"), password: form.get("password") },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setCSRF(identity.csrf);
      onSignedIn();
    } catch (error) {
      if (!controller.signal.aborted) setError((error as Error).message);
    } finally {
      if (!controller.signal.aborted) {
        request.current = null;
        setPosting(false);
      }
    }
  }

  return (
    <dialog
      ref={dialog}
      className="wiki-login-dialog"
      aria-labelledby="wiki-login-title"
      onCancel={(event) => {
        event.preventDefault();
        close();
      }}
      onClick={(event) => {
        if (event.target !== event.currentTarget) return;
        const bounds = event.currentTarget.getBoundingClientRect();
        if (
          event.clientX < bounds.left ||
          event.clientX > bounds.right ||
          event.clientY < bounds.top ||
          event.clientY > bounds.bottom
        )
          close();
      }}
    >
      <button
        className="icon wiki-login-close"
        aria-label={t("Close")}
        onClick={close}
      >
        <X size={18} />
      </button>
      <div className="login wiki-login-layout">
        <LoginStory t={t} />
        <section className="login-panel">
          <form onSubmit={login} aria-busy={posting}>
            <span className="eyebrow">{t("Welcome back")}</span>
            <h2 id="wiki-login-title">{t("Sign in to your workspace")}</h2>
            <p>{t("Use an account with access to this project.")}</p>
            <label>
              {t("Username")}
              <input
                ref={username}
                name="username"
                autoComplete="username"
                required
                maxLength={64}
                autoFocus
                disabled={posting}
              />
            </label>
            <label>
              {t("Password")}
              <input
                name="password"
                type="password"
                autoComplete="current-password"
                required
                maxLength={72}
                disabled={posting}
              />
            </label>
            {error && (
              <p className="error" role="alert">
                {error}
              </p>
            )}
            <button className="primary" disabled={posting}>
              {posting ? t("Signing in…") : t("Sign in")}
              <ArrowUp size={17} />
            </button>
            <small>
              {t("Need an account? Contact your desktop administrator.")}
            </small>
          </form>
        </section>
      </div>
    </dialog>
  );
}
