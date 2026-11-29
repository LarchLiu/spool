import { useEffect, useMemo, useState } from "react";
import { createRoot } from "react-dom/client";
import { ApplicationBoundary } from "./application-boundary";
import { api } from "./api";
import { appBasePath } from "./app-path";
import { parsePreferences, preferencesStorageKey } from "./preferences";
import { usePresentation } from "./use-presentation";
import type { ProjectFile } from "./types";
import { WikiReader } from "./wiki/reader";
import type { WikiHost } from "./wiki/host";
import type { WikiBundle } from "./wiki/model";
import "./style.css";
import "./wiki/reader.css";

function WikiPage() {
  const key =
    (appBasePath() === "/" ? "" : appBasePath()) + preferencesStorageKey;
  const [preferences, setPreferences] = useState(() => {
    try {
      return parsePreferences(localStorage.getItem(key));
    } catch {
      return parsePreferences(null);
    }
  });
  const { t, locale } = usePresentation(preferences);
  const [binding] = useState(() => {
    const params = new URLSearchParams(location.search);
    return {
      project: params.get("project") || "",
      account: params.get("account") || "",
      server: params.get("server") || location.host,
    };
  });
  const [error, setError] = useState("");
  const valid = /^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/;
  const host = useMemo<WikiHost>(() => {
    const path = `/project-plugins/${encodeURIComponent(binding.project)}/wiki`;
    const query = { account: binding.account };
    return {
      ...binding,
      t,
      locale,
      read: (revision, signal) =>
        api<WikiBundle>(
          path + "?" + new URLSearchParams({ ...query, revision }),
          undefined,
          signal,
        ),
      source: (reference, signal) =>
        api<ProjectFile>(
          path +
            "/source?" +
            new URLSearchParams({ ...query, path: reference.path }),
          undefined,
          signal,
        ),
    };
  }, [binding, t, locale]);
  useEffect(() => {
    const changed = (event: StorageEvent) => {
      if (event.key === key) setPreferences(parsePreferences(event.newValue));
    };
    window.addEventListener("storage", changed);
    return () => window.removeEventListener("storage", changed);
  }, [key]);
  useEffect(() => {
    if (!valid.test(binding.project) || !valid.test(binding.account))
      setError(t("Open this Wiki from the project sidebar."));
  }, [binding, t]);
  return error ? (
    <main className="application-error">
      <h1>{t("Wiki unavailable")}</h1>
      <p>{error}</p>
    </main>
  ) : (
    <WikiReader host={host} />
  );
}

createRoot(document.getElementById("root")!).render(
  <ApplicationBoundary>
    <WikiPage />
  </ApplicationBoundary>,
);
