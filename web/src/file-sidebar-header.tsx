import { useEffect, useRef, useState } from "react";
import {
  FolderOpen,
  Globe,
  PanelRightClose,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import type { Translator } from "./i18n";
import type { SessionWorkspace } from "./types";
import { SessionWorkspacePopover } from "./session-workspace.js";
import { CustomSelect } from "./custom-select";
import { workspaceDirectoryName } from "./session-workspace-state";

type FileSearch = {
  isOpen: boolean;
  onOpen: () => void;
  onChange: (query: string) => void;
  onClose: () => void;
};

export function FileSidebarHeader({
  name,
  workspace,
  workspaces,
  onSelectWorkspace,
  workspaceError,
  showWorkspaceInfo,
  pending = false,
  t,
  search,
  onRefresh,
  refreshLabel,
  onClose,
  onWeb,
}: {
  name?: string;
  workspace?: SessionWorkspace;
  workspaces?: SessionWorkspace[];
  onSelectWorkspace?: (path: string) => void;
  workspaceError?: string;
  showWorkspaceInfo?: boolean;
  pending?: boolean;
  t: Translator;
  search?: FileSearch;
  onRefresh?: () => void;
  refreshLabel?: string;
  onClose: () => void;
  onWeb?: () => void;
}) {
  const [query, setQuery] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const searchToggle = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);

  useEffect(() => {
    if (search?.isOpen) input.current?.focus();
    else if (restoreFocus.current) {
      searchToggle.current?.focus();
      restoreFocus.current = false;
    }
  }, [search?.isOpen]);

  function closeSearch() {
    restoreFocus.current = true;
    search?.onClose();
    setQuery("");
  }

  return (
    <header className="file-sidebar-header">
      {search?.isOpen ? (
        <div
          className="file-sidebar-search"
          role="search"
          aria-label={t("Search files")}
          onKeyDown={(event) => {
            if (event.key === "Escape") {
              event.preventDefault();
              event.stopPropagation();
              closeSearch();
            }
          }}
        >
          <input
            ref={input}
            type="search"
            value={query}
            placeholder={t("Search files")}
            aria-label={t("Search files")}
            disabled={pending}
            autoComplete="off"
            spellCheck={false}
            onChange={(event) => {
              setQuery(event.target.value);
              search.onChange(event.target.value);
            }}
          />
        </div>
      ) : (
        <div className="file-sidebar-title">
          <FolderOpen size={16} />
          <strong title={workspace?.path || name}>
            {workspace
              ? workspaceDirectoryName(workspace.path)
              : name || t("Files")}
          </strong>
          {!pending && workspace &&
            workspaces &&
            workspaces.length > 1 &&
            onSelectWorkspace && (
              <div className="file-workspace-select">
                <CustomSelect
                  iconOnly
                  menuClassName="file-workspace-menu"
                  maxVisibleOptions={5}
                  label={t("Switch directory")}
                  value={workspace.path}
                  options={workspaces.map((item) => ({
                    value: item.path,
                    label: `${workspaceDirectoryName(item.path)} · ${t(item.kind === "main" ? "Main checkout" : item.kind === "worktree" ? "Worktree" : "Directory")}${item.branch || item.commit ? ` · ${item.branch || item.commit}` : ""}`,
                    description: item.path,
                    disabled: !item.available,
                  }))}
                  onChange={onSelectWorkspace}
                />
              </div>
            )}
          {!pending && showWorkspaceInfo && (
            <SessionWorkspacePopover
              workspace={workspace}
              error={workspaceError}
              t={t}
            />
          )}
        </div>
      )}
      <div className="file-sidebar-actions">
        {onWeb && (
          <button className="icon" onClick={onWeb} title={t("Web panel")} aria-label={t("Web panel")}>
            <Globe size={18} />
          </button>
        )}
        {search && (
          <button
            ref={searchToggle}
            className="icon"
            disabled={pending}
            onClick={() => {
              if (search.isOpen) closeSearch();
              else {
                setQuery("");
                search.onOpen();
              }
            }}
            aria-expanded={search.isOpen}
            title={t(search.isOpen ? "Close file search" : "Search files")}
            aria-label={t(search.isOpen ? "Close file search" : "Search files")}
          >
            {search.isOpen ? <X size={18} /> : <Search size={18} />}
          </button>
        )}
        {onRefresh && (
          <button
            className="icon"
            disabled={pending}
            onClick={onRefresh}
            title={refreshLabel || t("Refresh files")}
            aria-label={refreshLabel || t("Refresh files")}
          >
            <RefreshCw size={18} />
          </button>
        )}
        <button
          className="icon"
          onClick={onClose}
          aria-label={t("Collapse file sidebar")}
          title={t("Collapse file sidebar")}
        >
          <PanelRightClose size={18} />
        </button>
      </div>
    </header>
  );
}
