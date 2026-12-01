import { useEffect, useState } from "react";
import { GitBranch, RefreshCw, X } from "lucide-react";
import { api } from "../api";
import { settingsCallWith } from "../settings-client";
import { knownMessage } from "../settings-ui";
import type { Translator } from "../i18n";
import { TaskSelect } from "./select";

export type TaskRepositoryInfo = {
  repository: boolean;
  remotes: string[];
  branches: string[];
  remote: string;
  remote_branches: string[];
  defaults: { remote: string; upstream: string; target: string };
  warning?: string;
};

export function useTaskRepository(
  project: string,
  remote: string,
  desktop = false,
  enabled = true,
) {
  const [state, setState] = useState<{
    key: string;
    data?: TaskRepositoryInfo;
    error?: string;
  }>();
  const [revision, setRevision] = useState(0);
  const key = `${project}\0${remote}\0${desktop}\0${revision}`;
  useEffect(() => {
    if (!project || !enabled) return;
    const controller = new AbortController();
    const request = desktop
      ? settingsCallWith<TaskRepositoryInfo>(
          { signal: controller.signal },
          "TaskRepository",
          project,
          remote,
        )
      : api<TaskRepositoryInfo>(
          `/projects/${encodeURIComponent(project)}/task-repository${remote ? `?remote=${encodeURIComponent(remote)}` : ""}`,
          undefined,
          controller.signal,
        );
    request.then(
      (data) => {
        if (!controller.signal.aborted) setState({ key, data });
      },
      (error) => {
        if (!controller.signal.aborted)
          setState({
            key,
            error: error instanceof Error ? error.message : String(error),
          });
      },
    );
    return () => controller.abort();
  }, [key, project, remote, desktop, enabled]);
  return {
    data: state?.key === key ? state.data : undefined,
    error: state?.key === key ? state.error : undefined,
    loading: enabled && !!project && state?.key !== key,
    refresh: () => setRevision((old) => old + 1),
  };
}

export function branchName(ref: string) {
  return ref.replace(/^refs\/heads\//, "");
}

export function repositoryDefaults<
  T extends { remote: string; upstream: string; target: string },
>(value: T, info: TaskRepositoryInfo): T {
  const remote = value.remote || info.defaults.remote;
  const next = {
    ...value,
    remote,
    upstream:
      value.upstream ||
      (remote === info.defaults.remote ? info.defaults.upstream : ""),
    target: value.target || info.defaults.target,
  };
  return next.remote === value.remote &&
    next.upstream === value.upstream &&
    next.target === value.target
    ? value
    : next;
}

export function RepositorySelect({
  label,
  value,
  options,
  onChange,
  t,
  remote = false,
  disabled = false,
}: {
  label: string;
  value: string;
  options: string[];
  onChange: (value: string) => void;
  t: Translator;
  remote?: boolean;
  disabled?: boolean;
}) {
  return (
    <TaskSelect
      aria-label={label}
      value={value}
      onChange={onChange}
      disabled={disabled}
    >
      <option value="">
        {t(remote ? "Select a remote" : "Select a branch")}
      </option>
      {!!value && !options.includes(value) && (
        <option value={value}>
          {remote ? value : branchName(value)} ({t("Unavailable")})
        </option>
      )}
      {options.map((option) => (
        <option key={option} value={option}>
          {remote ? option : branchName(option)}
        </option>
      ))}
    </TaskSelect>
  );
}

export function RepositoryFields({
  value,
  repository,
  onChange,
  t,
  disabled = false,
}: {
  value: { remote: string; upstream: string; target: string };
  repository: ReturnType<typeof useTaskRepository>;
  onChange: (patch: Partial<typeof value>) => void;
  t: Translator;
  disabled?: boolean;
}) {
  const { data, loading, error } = repository;
  return (
    <div className="tf-repository-fields">
      <div className="tf-config-grid tf-config-repository">
        <label>
          {t("Remote")}
          <RepositorySelect
            label={t("Remote")}
            value={value.remote}
            options={data?.remotes || []}
            remote
            t={t}
            disabled={disabled || loading || !data?.repository}
            onChange={(remote) => onChange({ remote, upstream: "" })}
          />
        </label>
        <label>
          {t("Upstream branch")}
          <RepositorySelect
            label={t("Upstream branch")}
            value={value.upstream}
            options={data?.remote === value.remote ? data.remote_branches : []}
            t={t}
            disabled={disabled || loading || !value.remote || !data?.repository}
            onChange={(upstream) => onChange({ upstream })}
          />
        </label>
        <label>
          {t("Target branch")}
          <RepositorySelect
            label={t("Target branch")}
            value={value.target}
            options={data?.branches || []}
            t={t}
            disabled={disabled || loading || !data?.repository}
            onChange={(target) => onChange({ target })}
          />
        </label>
      </div>
      <div className="tf-repository-status">
        <span role={error ? "alert" : "status"}>
          {error
            ? knownMessage(error, t)
            : loading
              ? t("Reading Git repository…")
              : !data?.repository
                ? t("This project is not a Git repository.")
                : data.warning
                  ? knownMessage(data.warning, t)
                  : t("Branches are read from the project repository.")}
        </span>
        <button
          type="button"
          onClick={repository.refresh}
          disabled={loading}
          aria-label={t("Refresh Git branches")}
        >
          <RefreshCw size={13} aria-hidden="true" />
          {t("Refresh")}
        </button>
      </div>
    </div>
  );
}

export function BranchPicker({
  label,
  value,
  branches,
  onChange,
  t,
  disabled = false,
}: {
  label: string;
  value: string[];
  branches: string[];
  onChange: (value: string[]) => void;
  t: Translator;
  disabled?: boolean;
}) {
  return (
    <div className="tf-branch-picker" role="group" aria-label={label}>
      <span className="tf-branch-heading">
        <GitBranch size={15} aria-hidden="true" />
        {label}
      </span>
      <TaskSelect
        aria-label={label}
        value=""
        disabled={
          disabled || !branches.some((branch) => !value.includes(branch))
        }
        onChange={(branch) => {
          if (branch && !value.includes(branch)) onChange([...value, branch]);
        }}
      >
        <option value="">{t("Select a branch")}</option>
        {branches
          .filter((branch) => !value.includes(branch))
          .map((branch) => (
            <option key={branch} value={branch}>
              {branchName(branch)}
            </option>
          ))}
      </TaskSelect>
      {!!value.length && (
        <div className="tf-branch-tags">
          {value.map((branch) => (
            <button
              type="button"
              key={branch}
              disabled={disabled}
              aria-label={`${t("Remove")} · ${branchName(branch)}`}
              title={branch}
              onClick={() =>
                onChange(value.filter((other) => other !== branch))
              }
            >
              <span>
                {branchName(branch)}
                {!branches.includes(branch) && ` (${t("Unavailable")})`}
              </span>
              <X size={12} aria-hidden="true" />
            </button>
          ))}
        </div>
      )}
      <p className="tf-branch-hint">
        {t("No branches selected means no merge permission.")}
      </p>
    </div>
  );
}
