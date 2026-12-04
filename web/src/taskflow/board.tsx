import { TaskSelect } from "./select";
import { SegmentedTabs } from "../segmented-tabs";
import { TaskModal } from "./modal";
import { useState, useEffect, useRef, useCallback } from "react";
import {
  ArrowDown,
  ArrowUp,
  CheckCheck,
  Columns3,
  Download,
  Folder,
  List,
  ListTodo,
  Menu,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Search,
  Upload,
  UserRound,
  X,
} from "lucide-react";
import { ActionMenu } from "../action-menu";
import { api } from "../api";
import { userName } from "../user-name";
import type { ProfileSnapshot } from "../user-profiles";
import type { Project } from "../types";
import type { Translator } from "../i18n";
import { boardPath } from "./client";
import type { Board, Collection, Item, Task, SavedView } from "./types";
import { MarkdownMessage } from "../markdown-message";
import { TaskForm, useTaskData } from "./workspace";
import { ProjectPluginTitle } from "../project-plugin-title";
import "./board.css";

export function KanbanBoard({
  account,
  project,
  t,
  openTask,
  initialItem,
  workspaceLink,
}: {
  account: string;
  project: Project;
  t: Translator;
  openTask: (task: Task) => void;
  initialItem?: string;
  workspaceLink?: string;
}) {
  const [collection, setCollection] = useState(""),
    [view, setView] = useState("kanban"),
    [search, setSearch] = useState(""),
    [priority, setPriority] = useState(""),
    [itemEditor, setItemEditor] = useState<{
      session: symbol;
      item: Item;
      saving: boolean;
      error: string;
    } | null>(null),
    [taskItem, setTaskItem] = useState<Item | null>(null),
    [collectionDraft, setCollectionDraft] = useState<Collection | null>(null),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const [viewName, setViewName] = useState<string | null>(null),
    [assignee, setAssignee] = useState(""),
    [order, setOrder] = useState<string[]>([]);
  const [extraction, setExtraction] = useState<{
    request: string;
    markdown: string;
  } | null>(null);
  const [sourceOpened, setSourceOpened] = useState("");
  const [compact, setCompact] = useState(
    () => matchMedia("(max-width: 720px)").matches,
  );
  const [navigationOpen, setNavigationOpen] = useState(false);
  const [actionsOpen, setActionsOpen] = useState(false);
  const draft = itemEditor?.item;
  const openItem = useCallback((item: Item) => {
    setItemEditor({ session: Symbol(), item, saving: false, error: "" });
  }, []);
  const setDraft = (item: Item) => {
    setItemEditor((current) =>
      current && current.session === itemEditor?.session
        ? { ...current, item }
        : current,
    );
  };
  const navigation = useRef<HTMLElement>(null);
  const columnViewport = useRef<HTMLDivElement>(null);
  const navigationButton = useRef<HTMLButtonElement>(null);
  const actionsButton = useRef<HTMLButtonElement>(null);
  const importPicker = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const media = matchMedia("(max-width: 720px)");
    const update = () => {
      setCompact(media.matches);
      setNavigationOpen(false);
    };
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, []);
  useEffect(() => {
    if (!compact || !navigationOpen) return;
    const controls = () =>
      Array.from(
        navigation.current?.querySelectorAll<HTMLElement>(
          'button:not(:disabled), input:not(:disabled), [tabindex="0"]',
        ) || [],
      ).filter((element) => element.offsetParent !== null);
    controls()[0]?.focus();
    const key = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setNavigationOpen(false);
      } else if (event.key === "Tab") {
        const elements = controls(),
          at = elements.indexOf(document.activeElement as HTMLElement);
        if (
          (event.shiftKey && at <= 0) ||
          (!event.shiftKey && at === elements.length - 1)
        ) {
          event.preventDefault();
          (event.shiftKey ? elements.at(-1) : elements[0])?.focus();
        }
      }
    };
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("keydown", key);
      navigationButton.current?.focus({ preventScroll: true });
    };
  }, [compact, navigationOpen]);
  useEffect(() => {
    const viewport = columnViewport.current;
    if (!viewport) return;
    let snapTimer: number | undefined;
    const restoreSnap = () => viewport.classList.remove("is-wheel-scrolling");
    const wheel = (event: WheelEvent) => {
      if (event.defaultPrevented || !event.cancelable || event.ctrlKey || event.metaKey)
        return;
      const { deltaMode, deltaX, deltaY } = event;
      const horizontal = event.shiftKey || Math.abs(deltaX) >= Math.abs(deltaY);
      if (event.target instanceof Element && event.target.closest(".tf-column")) {
        if (horizontal) event.preventDefault();
        return;
      }
      // Keep native horizontal scrolling and only map vertical wheel input on
      // the space between or around columns.
      if (horizontal || viewport.scrollWidth <= viewport.clientWidth) return;
      const unit =
        deltaMode === WheelEvent.DOM_DELTA_LINE
          ? 16
          : deltaMode === WheelEvent.DOM_DELTA_PAGE ? viewport.clientWidth : 1;
      event.preventDefault();
      if (compact) {
        // Let the wheel deltas accumulate before snapping to the nearest column.
        viewport.classList.add("is-wheel-scrolling");
        clearTimeout(snapTimer);
        snapTimer = window.setTimeout(restoreSnap, 150);
      }
      viewport.scrollBy({ left: deltaY * unit, behavior: "instant" });
    };
    viewport.addEventListener("wheel", wheel, { passive: false });
    return () => {
      viewport.removeEventListener("wheel", wheel);
      clearTimeout(snapTimer);
      restoreSnap();
    };
  }, [compact, view]);
  const sourceItem = useTaskData<Board>(
    boardPath(project.id) + "?item=" + encodeURIComponent(initialItem || ""),
    account,
    !!initialItem && sourceOpened !== initialItem,
  );
  useEffect(() => {
    const item = sourceItem.data?.items.find((item) => item.id === initialItem);
    if (item) {
      openItem(item);
      setSourceOpened(item.id);
    }
  }, [sourceItem.data, initialItem, openItem]);
  const [selectedView, setSelectedView] = useState<SavedView | null>(null),
    [group, setGroup] = useState("status"),
    [sort, setSort] = useState("manual"),
    [descending, setDescending] = useState(false),
    [columns, setColumns] = useState([
      "title",
      "status",
      "priority",
      "assignee",
      "labels",
      "task",
    ]),
    [awaitingReview, setAwaitingReview] = useState(false);
  const board = useTaskData<Board>(
    boardPath(project.id) +
      "?" +
      new URLSearchParams({
        collections: collection,
        search,
        priority,
        assignee,
        awaiting_review: awaitingReview ? "true" : "",
      }),
    account,
  );
  const editScope = `${account}\n${project.id}`;
  const [lastPermission, setLastPermission] = useState<{
    scope: string;
    allowed: boolean | undefined;
  }>({ scope: editScope, allowed: undefined });
  // Reuse the project-wide permission while a filter loads, but never after
  // an error (the data hook may still have a previous successful snapshot).
  const editPermission = board.error
    ? undefined
    : board.data
      ? board.data.can_edit
      : lastPermission.scope === editScope
        ? lastPermission.allowed
        : undefined;
  if (
    lastPermission.scope !== editScope ||
    lastPermission.allowed !== editPermission
  ) {
    setLastPermission({ scope: editScope, allowed: editPermission });
  }
  const canEdit = editPermission === true;
  const itemDisabled = !canEdit || busy || itemEditor?.saving === true;
  const profiles = useTaskData<ProfileSnapshot>("/profiles", account);
  const assigneeName = (id: string) => {
    if (!id) return t("Unassigned");
    const person = profiles.data?.people.find((person) => person.id === id);
    return person
      ? userName(person)
      : id === account
        ? t("Assigned to me")
        : id;
  };
  const assignees = [
    ...new Set([
      "",
      account,
      ...(profiles.data?.people.map((person) => person.id) || []),
      ...(board.data?.items.map((item) => item.assignee) || []),
      draft?.assignee || "",
    ]),
  ];
  const download = (contents: string, name: string, type: string) => {
    const href = URL.createObjectURL(new Blob([contents], { type })),
      link = document.createElement("a");
    link.href = href;
    link.download = name;
    link.click();
    URL.revokeObjectURL(href);
  };
  const fresh = (): Item => ({
    id: "",
    project_id: project.id,
    version: 0,
    content_version: 0,
    title: "",
    description: "",
    acceptance: "",
    status: "draft",
    priority: priority || "P2",
    assignee: assignee || account,
    labels: [],
    collections: collection ? collection.split(",") : [],
    archived: false,
    deleted: false,
    updated_at: 0,
  });
  const save = async (kind: string, value: unknown) => {
    // Saved views are personal and do not require planning edit access.
    if (!canEdit && kind !== "views") return false;
    setBusy(true);
    setError("");
    try {
      await api(boardPath(project.id) + "/" + kind, value);
      board.refresh();
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      return false;
    } finally {
      setBusy(false);
    }
  };
  const saveItem = async (item: Item) => {
    if (!itemEditor || itemDisabled) return;
    const { session } = itemEditor;
    // A reopened item (or another new item with an empty ID) is a new editor.
    const updateEditor = (update: typeof itemEditor | null) => {
      setItemEditor((current) => current?.session === session ? update : current);
    };
    updateEditor({ ...itemEditor, saving: true, error: "" });
    try {
      await api(boardPath(project.id) + "/items", item);
      board.refresh();
      updateEditor(null);
    } catch (e) {
      updateEditor({
        ...itemEditor,
        saving: false,
        error: e instanceof Error ? e.message : String(e),
      });
    }
  };
  const items =
    board.data?.items
      .filter(
        (item) =>
          !item.archived &&
          (!collection ||
            collection
              .split(",")
              .some((ref) => item.collections.includes(ref))) &&
          (!priority || item.priority === priority) &&
          (!assignee || item.assignee === assignee) &&
          (item.title + item.description)
            .toLowerCase()
            .includes(search.toLowerCase()),
      )
      .sort((a, b) => {
        if (sort !== "manual") {
          const result =
            sort === "updated_at"
              ? a.updated_at - b.updated_at
              : String(
                  a[sort as "title" | "priority" | "status"] || "",
                ).localeCompare(
                  String(b[sort as "title" | "priority" | "status"] || ""),
                );
          return (descending ? -1 : 1) * result || a.id.localeCompare(b.id);
        }
        const ai = order.indexOf(a.id),
          bi = order.indexOf(b.id);
        return (
          (ai < 0 ? Number.MAX_SAFE_INTEGER : ai) -
          (bi < 0 ? Number.MAX_SAFE_INTEGER : bi)
        );
      }) || [];
  const statusStages = [
    { id: "draft", label: "Draft" },
    { id: "ready", label: "Ready" },
    { id: "running", label: "Working" },
    { id: "review", label: "Awaiting review" },
    { id: "done", label: "Completed" },
    ...(items.some((i) => i.status === "canceled")
      ? [{ id: "canceled", label: "Canceled" as const }]
      : []),
  ] as const;
  const stages =
    group === "status"
      ? statusStages
      : [
          ...new Set(
            items.map((item) =>
              group === "priority" ? item.priority : item.assignee,
            ),
          ),
        ]
          .sort()
          .map((value) => ({
            id: value,
            label: group === "assignee" ? assigneeName(value) : value,
          }));
  const groupValue = (item: Item) =>
    group === "priority"
      ? item.priority
      : group === "assignee"
        ? item.assignee
        : item.status;
  const collectionName = board.data?.collections.find(
    (c) => c.id === collection,
  )?.name;
  const columnLabels = {
    title: "Title",
    status: "Status",
    priority: "Priority",
    assignee: "Assignee",
    labels: "Labels",
    task: "Tasks",
  } as const;
  const statusLabel = (status: string) =>
    t(statusStages.find((stage) => stage.id === status)?.label || "Draft");
  const exportPlanning = async (markdown = false) => {
    setActionsOpen(false);
    try {
      const value = await api<{ markdown: string }>(
        boardPath(project.id) +
          "/export" +
          (markdown ? "?format=markdown" : ""),
      );
      download(
        markdown ? value.markdown : JSON.stringify(value, null, 2),
        markdown ? "spool-planning.md" : "spool-planning.json",
        markdown ? "text/markdown" : "application/json",
      );
    } catch (e) {
      setError(String(e));
    }
  };
  const reordered = async (item: Item, delta: number) => {
    const ids = items.map((i) => i.id),
      index = ids.indexOf(item.id),
      next = index + delta;
    if (next < 0 || next >= ids.length) return;
    [ids[index], ids[next]] = [ids[next], ids[index]];
    setOrder(ids);
    setSort("manual");
    if (selectedView) {
      const v = { ...selectedView, order: ids, sort_by: "manual" };
      if (await save("views", v))
        setSelectedView({ ...v, version: v.version + 1 });
    } else {
      const c = board.data?.collections.find((c) => c.id === collection);
      if (c) await save("collections", { ...c, order: ids });
      else {
        await save("views", {
          schema_version: 1,
          name: t("All items"),
          type: view,
          collections: [],
          search,
          priority,
          assignee,
          order: ids,
          group_by: group,
          sort_by: "manual",
          columns,
        });
      }
    }
  };
  const row = (item: Item) => (
    <article
      className="tf-board-card"
      key={item.id}
      draggable={canEdit}
      onDragStart={(e) =>
        e.dataTransfer.setData("application/spool-item", item.id)
      }
    >
      <button className="tf-card-open" onClick={() => openItem({ ...item })}>
        <strong>{item.title}</strong>
        <span className="tf-card-meta">
          <span className="tf-card-priority" data-priority={item.priority}>
            {item.priority}
          </span>
          <span>
            {item.assignee === account
              ? t("Assigned to me")
              : assigneeName(item.assignee)}
          </span>
        </span>
        {!!item.labels.length && (
          <span className="tf-card-labels">
            {item.labels.map((label) => (
              <span key={label}>{label}</span>
            ))}
          </span>
        )}
        {item.task_id && (
          <small>
            <ListTodo size={12} />
            {item.task_id.slice(0, 8)}
          </small>
        )}
      </button>
      {canEdit && (
        <div className="tf-card-order">
          <button
            className="icon"
            aria-label={t("Move up")}
            title={t("Move up")}
            onClick={() => void reordered(item, -1)}
          >
            <ArrowUp size={13} />
          </button>
          <button
            className="icon"
            aria-label={t("Move down")}
            title={t("Move down")}
            onClick={() => void reordered(item, 1)}
          >
            <ArrowDown size={13} />
          </button>
        </div>
      )}
    </article>
  );
  return (
    <main className="tf-board">
      <header className="tf-board-toolbar" inert={compact && navigationOpen}>
        <div className="tf-board-brand">
          <button
            ref={navigationButton}
            className="icon tf-board-navigation-toggle"
            aria-label={t("Open sidebar")}
            title={t("Collections")}
            aria-expanded={navigationOpen}
            aria-controls="board-navigation"
            onClick={() => setNavigationOpen((open) => !open)}
          >
            <Menu size={17} />
          </button>
          <Columns3 size={19} className="tf-board-mark" aria-hidden="true" />
          <ProjectPluginTitle
            as="h1"
            feature={t("Kanban")}
            project={project.name}
          />
        </div>
        <div className="tf-board-actions">
          <SegmentedTabs
            label={t("View")}
            className="tf-view-tabs"
            value={view}
            onChange={setView}
            options={[
              {
                value: "kanban",
                label: t("Kanban"),
                title: t("Kanban"),
                accessibleLabel: t("Kanban"),
                icon: <Columns3 size={14} aria-hidden="true" />,
              },
              {
                value: "table",
                label: t("Table"),
                title: t("Table"),
                accessibleLabel: t("Table"),
                icon: <List size={14} aria-hidden="true" />,
              },
            ]}
          />
          <button
            className="tf-board-task-link"
            aria-label={t("Project tasks")}
            title={t("Project tasks")}
            onClick={() => openTask({ project_id: project.id, id: "" } as Task)}
          >
            <ListTodo size={15} />
            <span>{t("Project tasks")}</span>
          </button>
          <button
            className="icon"
            aria-label={t("Refresh")}
            title={t("Refresh")}
            onClick={board.refresh}
          >
            <RefreshCw size={15} />
          </button>
        </div>
      </header>
      {workspaceLink && (
        <p className="tf-board-workspace-link" role="status">
          <a href={workspaceLink} target={"spool-workspace-" + account}>
            {t("Open workspace")}
          </a>
        </p>
      )}
      <div className="tf-board-layout">
        {compact && navigationOpen && (
          <button
            className="tf-board-scrim"
            aria-label={t("Close sidebar")}
            onClick={() => setNavigationOpen(false)}
          />
        )}
        <aside
          ref={navigation}
          id="board-navigation"
          className={"tf-collections" + (navigationOpen ? " is-open" : "")}
          inert={compact && !navigationOpen}
          role={compact && navigationOpen ? "dialog" : undefined}
          aria-modal={compact && navigationOpen ? true : undefined}
          aria-label={t("Collections")}
        >
          <div className="tf-collection-context">
            <span>{t("Kanban")}</span>
            <strong title={project.name}>{project.name}</strong>
            {compact && (
              <button
                className="icon"
                aria-label={t("Close sidebar")}
                onClick={() => setNavigationOpen(false)}
              >
                <X size={16} />
              </button>
            )}
          </div>
          <label className="tf-board-search">
            <Search size={14} />
            <input
              aria-label={t("Search items")}
              placeholder={t("Search items")}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </label>
          <nav className="tf-collection-list" aria-label={t("Collections")}>
            <div className="tf-collection-heading">
              <h2>{t("Collections")}</h2>
              <button
                className="icon"
                disabled={!canEdit}
                aria-label={t("New collection")}
                onClick={() => {
                  setNavigationOpen(false);
                  setCollectionDraft({
                    id: "",
                    project_id: project.id,
                    version: 0,
                    name: "",
                    description: "",
                    deleted: false,
                  });
                }}
              >
                <Plus size={15} />
              </button>
            </div>
            <button
              className="tf-collection-link"
              aria-pressed={!collection && !selectedView}
              onClick={() => {
                setCollection("");
                setSelectedView(null);
                setOrder([]);
                setNavigationOpen(false);
              }}
            >
              <ListTodo size={15} />
              <span>{t("All items")}</span>
            </button>
            {board.data?.collections.map((c) => (
              <div key={c.id} className="tf-collection-row">
                <button
                  className="tf-collection-link"
                  aria-pressed={collection === c.id && !selectedView}
                  onClick={() => {
                    setCollection(c.id);
                    setSelectedView(null);
                    setOrder(c.order || []);
                    setNavigationOpen(false);
                  }}
                >
                  <Folder size={15} />
                  <span>{c.name}</span>
                </button>
                {canEdit && collection === c.id && (
                  <button
                    className="icon"
                    onClick={() => {
                      setNavigationOpen(false);
                      setCollectionDraft({ ...c });
                    }}
                    aria-label={t("Edit")}
                  >
                    <MoreHorizontal size={15} />
                  </button>
                )}
              </div>
            ))}
            <div className="tf-collection-heading">
              <h2>{t("Saved views")}</h2>
            </div>
            {board.data?.views.map((v) => (
              <button
                key={v.id}
                className="tf-collection-link"
                aria-pressed={selectedView?.id === v.id}
                onClick={() => {
                  setNavigationOpen(false);
                  setView(v.type);
                  setCollection(v.collections.join(","));
                  setSearch(v.search);
                  setPriority(v.priority);
                  setAssignee(v.assignee);
                  setOrder(v.order);
                  setSelectedView(v);
                  setGroup(v.group_by || "status");
                  setSort(v.sort_by || "manual");
                  setDescending(!!v.descending);
                  setColumns(
                    v.columns?.length
                      ? v.columns
                      : [
                          "title",
                          "status",
                          "priority",
                          "assignee",
                          "labels",
                          "task",
                        ],
                  );
                }}
              >
                {v.type === "table" ? (
                  <List size={15} />
                ) : (
                  <Columns3 size={15} />
                )}
                <span>{v.name}</span>
              </button>
            ))}
            {selectedView && (
              <div className="tf-toolbar">
                <button onClick={() => setViewName(selectedView.name)}>
                  {t("Edit")}
                </button>
                <button
                  onClick={() =>
                    void save("views", { ...selectedView, deleted: true }).then(
                      (ok) => {
                        if (ok) setSelectedView(null);
                      },
                    )
                  }
                >
                  {t("Delete")}
                </button>
              </div>
            )}
            <button
              className="tf-collection-link tf-collection-save"
              onClick={() => setViewName("")}
            >
              <Plus size={15} />
              <span>{t("Save current view")}</span>
            </button>
            {viewName !== null && (
              <form
                className="tf-view-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  void save("views", {
                    id: selectedView?.id || "",
                    version: selectedView?.version || 0,
                    schema_version: 1,
                    name: viewName,
                    type: view,
                    collections: collection ? collection.split(",") : [],
                    search,
                    priority,
                    assignee,
                    order,
                    group_by: group,
                    sort_by: sort,
                    descending,
                    columns,
                  }).then((ok) => {
                    if (ok) {
                      setViewName(null);
                      setSelectedView(null);
                    }
                  });
                }}
              >
                <input
                  aria-label={t("View name")}
                  autoFocus
                  required
                  value={viewName}
                  onChange={(e) => setViewName(e.target.value)}
                />
                <button disabled={busy}>{t("Save")}</button>
                <button type="button" onClick={() => setViewName(null)}>
                  {t("Cancel")}
                </button>
              </form>
            )}
          </nav>
          <div className="tf-collection-footer">
            <button
              className="tf-collection-link"
              onClick={() => setAssignee(assignee ? "" : account)}
              aria-pressed={assignee === account}
            >
              <UserRound size={15} />
              <span>{t("Assigned to me")}</span>
            </button>
            <button
              className="tf-collection-link"
              aria-pressed={awaitingReview}
              onClick={() => setAwaitingReview((v) => !v)}
            >
              <CheckCheck size={15} />
              <span>{t("Awaiting my review")}</span>
            </button>
          </div>
        </aside>
        <section className="tf-board-main" inert={compact && navigationOpen}>
          <div className="tf-board-content-header">
            <div className="tf-board-context">
              <h2>{selectedView?.name || collectionName || t("All items")}</h2>
              <span>{items.length}</span>
              {editPermission === false && (
                <span role="status">{t("Read-only")}</span>
              )}
            </div>
            <div className="tf-board-actions">
              <button
                type="button"
                className="tf-primary"
                disabled={!canEdit || busy}
                onClick={() => openItem(fresh())}
              >
                <Plus size={15} />
                {t("Add item")}
              </button>
              <button
                ref={actionsButton}
                className="icon"
                aria-label={t("More")}
                title={t("More")}
                aria-haspopup="menu"
                aria-expanded={actionsOpen}
                onClick={() => setActionsOpen((open) => !open)}
              >
                <MoreHorizontal size={17} />
              </button>
            </div>
          </div>
          <div className="tf-board-filters">
            <label>
              {t("Group by")}
              <TaskSelect
                aria-label={t("Group by")}
                value={group}
                onChange={(e) => setGroup(e)}
              >
                <option value="status">{t("Status")}</option>
                <option value="priority">{t("Priority")}</option>
                <option value="assignee">{t("Assignee")}</option>
              </TaskSelect>
            </label>
            <label>
              {t("Sort by")}
              <TaskSelect
                aria-label={t("Sort by")}
                value={sort}
                onChange={(e) => setSort(e)}
              >
                {(
                  [
                    ["manual", "Manual order"],
                    ["title", "Title"],
                    ["priority", "Priority"],
                    ["updated_at", "Updated"],
                    ["status", "Status"],
                  ] as const
                ).map(([key, label]) => (
                  <option key={key} value={key}>
                    {t(label)}
                  </option>
                ))}
              </TaskSelect>
            </label>
            <label>
              <input
                type="checkbox"
                checked={descending}
                onChange={(e) => setDescending(e.target.checked)}
              />
              {t("Descending")}
            </label>
            {view === "table" && (
              <details className="tf-board-visible-columns">
                <summary>{t("Visible columns")}</summary>
                <div>
                  {[
                    "title",
                    "status",
                    "priority",
                    "assignee",
                    "labels",
                    "task",
                  ].map((column) => (
                    <label key={column}>
                      <input
                        type="checkbox"
                        disabled={column === "title"}
                        checked={columns.includes(column)}
                        onChange={(e) =>
                          setColumns(
                            e.target.checked
                              ? [...columns, column]
                              : columns.filter((c) => c !== column),
                          )
                        }
                      />
                      {t(columnLabels[column as keyof typeof columnLabels])}
                    </label>
                  ))}
                </div>
              </details>
            )}
            <TaskSelect
              value={priority}
              onChange={(e) => setPriority(e)}
              aria-label={t("Priority")}
            >
              <option value="">{t("All priorities")}</option>
              {["P1", "P2", "P3"].map((p) => (
                <option key={p}>{p}</option>
              ))}
            </TaskSelect>
          </div>
          {board.data?.collections.find((c) => c.id === collection)
            ?.description && (
            <div className="tf-board-description">
              <MarkdownMessage t={t}>
                {
                  board.data.collections.find((c) => c.id === collection)!
                    .description
                }
              </MarkdownMessage>
            </div>
          )}
          {(board.error || error) && (
            <p role="alert" className="tf-error">
              {board.error || error}
            </p>
          )}
          {board.nextCursor && (
            <button onClick={board.loadMore}>{t("Show more")}</button>
          )}
          {view === "kanban" ? (
            <div
              ref={columnViewport}
              className="tf-columns"
              role="region"
              aria-label={t("Kanban")}
              tabIndex={0}
            >
              {stages.map((stage) => (
                <section
                  className="tf-column"
                  key={stage.id}
                  aria-label={
                    group === "status" ? t(stage.label as "Draft") : stage.label
                  }
                  onDragOver={(e) => {
                    if (canEdit) e.preventDefault();
                  }}
                  onDrop={(e) => {
                    e.preventDefault();
                    if (!canEdit) return;
                    const item = items.find(
                      (i) =>
                        i.id ===
                        e.dataTransfer.getData("application/spool-item"),
                    );
                    if (!item) return;
                    if (group !== "status") {
                      void save("items", { ...item, [group]: stage.id });
                      return;
                    }
                    if (item.task_id) {
                      const task = board.data?.tasks.find(
                        (t) => t.id === item.task_id,
                      );
                      if (task) openTask(task);
                      return;
                    }
                    if (stage.id === "running") {
                      setTaskItem(item);
                      return;
                    }
                    if (["draft", "ready", "done"].includes(stage.id))
                      void save("items", { ...item, status: stage.id });
                  }}
                >
                  <h2>
                    <span className="tf-status" data-status={stage.id}>
                      {group === "status"
                        ? t(stage.label as "Draft")
                        : stage.label}
                    </span>
                    <span className="tf-column-count">
                      {items.filter((i) => groupValue(i) === stage.id).length}
                    </span>
                    {(group !== "status" ||
                      stage.id === "draft" ||
                      stage.id === "ready") && (
                      <button
                        type="button"
                        className="icon tf-column-add"
                        aria-label={t("Add item")}
                        title={t("Add item")}
                        disabled={!canEdit || busy}
                        onClick={() =>
                          openItem({
                            ...fresh(),
                            ...(group === "status"
                              ? { status: stage.id }
                              : group === "priority"
                                ? { priority: stage.id }
                                : { assignee: stage.id }),
                          })
                        }
                      >
                        <Plus size={14} />
                      </button>
                    )}
                  </h2>
                  <div className="tf-column-items">
                    {items.filter((i) => groupValue(i) === stage.id).map(row)}
                  </div>
                </section>
              ))}
            </div>
          ) : (
            <div className="tf-table-scroll">
              <table>
                <thead>
                  <tr>
                    {columns.map((column) => (
                      <th
                        key={column}
                        aria-sort={
                          sort === column
                            ? descending
                              ? "descending"
                              : "ascending"
                            : undefined
                        }
                      >
                        <button
                          onClick={() => {
                            setSort(
                              column === "task" ||
                                column === "labels" ||
                                column === "assignee"
                                ? "title"
                                : column,
                            );
                            setDescending((v) => !v);
                          }}
                        >
                          {t(columnLabels[column as keyof typeof columnLabels])}
                          {sort === column &&
                            (descending ? (
                              <ArrowDown size={12} />
                            ) : (
                              <ArrowUp size={12} />
                            ))}
                        </button>
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {items.map((item) => (
                    <tr key={item.id} onClick={() => openItem({ ...item })}>
                      {columns.map((column) => (
                        <td key={column}>
                          {column === "title" ? (
                            <button>{item.title}</button>
                          ) : column === "status" ? (
                            <span
                              className="tf-status"
                              data-status={item.status}
                            >
                              {statusLabel(item.status)}
                            </span>
                          ) : column === "task" ? (
                            item.task_id?.slice(0, 8)
                          ) : column === "labels" ? (
                            item.labels.join(" · ")
                          ) : column === "assignee" ? (
                            item.assignee === account ? (
                              t("Assigned to me")
                            ) : (
                              assigneeName(item.assignee)
                            )
                          ) : (
                            String(
                              item[
                                column as "status" | "priority" | "assignee"
                              ],
                            )
                          )}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        {draft && (
          <aside className="tf-item-detail">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void saveItem(draft);
              }}
            >
              <div className="tf-toolbar">
                <h2>{t("Item details")}</h2>
                <button
                  type="button"
                  className="icon"
                  aria-label={t("Close")}
                  onClick={() => setItemEditor(null)}
                >
                  <X size={17} />
                </button>
              </div>
              <fieldset disabled={itemDisabled}>
                <label>
                  {t("Title")}
                  <input
                    required
                    value={draft.title}
                    onChange={(e) =>
                      setDraft({ ...draft, title: e.target.value })
                    }
                  />
                </label>
                <label>
                  {t("Description")}
                  <textarea
                    rows={7}
                    value={draft.description}
                    onChange={(e) =>
                      setDraft({ ...draft, description: e.target.value })
                    }
                  />
                </label>
                <label>
                  {t("Acceptance criteria")}
                  <textarea
                    rows={5}
                    value={draft.acceptance}
                    onChange={(e) =>
                      setDraft({ ...draft, acceptance: e.target.value })
                    }
                  />
                </label>
                <label>
                  {t("Status")}
                  <TaskSelect
                    aria-label={t("Status")}
                    disabled={!!draft.task_id}
                    value={draft.status}
                    onChange={(e) => setDraft({ ...draft, status: e })}
                  >
                    {[
                      "draft",
                      "ready",
                      ...(draft.id ? ["done"] : []),
                      ...(draft.task_id &&
                      !["draft", "ready", "done"].includes(draft.status)
                        ? [draft.status]
                        : []),
                    ].map((status) => (
                      <option key={status} value={status}>
                        {statusLabel(status)}
                      </option>
                    ))}
                  </TaskSelect>
                </label>
                <label>
                  {t("Priority")}
                  <TaskSelect
                    value={draft.priority}
                    onChange={(e) => setDraft({ ...draft, priority: e })}
                  >
                    {["P1", "P2", "P3"].map((p) => (
                      <option key={p}>{p}</option>
                    ))}
                  </TaskSelect>
                </label>
                <label>
                  {t("Assignee")}
                  <TaskSelect
                    aria-label={t("Assignee")}
                    value={draft.assignee}
                    onChange={(assignee) => setDraft({ ...draft, assignee })}
                  >
                    {assignees.map((id) => (
                      <option key={id} value={id}>
                        {assigneeName(id)}
                      </option>
                    ))}
                  </TaskSelect>
                </label>
                <label>
                  {t("Labels")}
                  <input
                    value={draft.labels.join(", ")}
                    onChange={(e) =>
                      setDraft({
                        ...draft,
                        labels: e.target.value
                          .split(",")
                          .map((x) => x.trim())
                          .filter(Boolean),
                      })
                    }
                  />
                </label>
                <h3>{t("Collections")}</h3>
                {board.data?.collections.map((c) => (
                  <label key={c.id}>
                    <input
                      type="checkbox"
                      checked={draft.collections.includes(c.id)}
                      onChange={(e) =>
                        setDraft({
                          ...draft,
                          collections: e.target.checked
                            ? [...draft.collections, c.id]
                            : draft.collections.filter((x) => x !== c.id),
                        })
                      }
                    />
                    {c.name}
                  </label>
                ))}
                {itemEditor.error && (
                  <p role="alert" className="tf-error">{itemEditor.error}</p>
                )}
                <div className="tf-toolbar">
                  <button className="tf-primary">{t("Save")}</button>
                  {draft.id && (
                    <button
                      type="button"
                      onClick={() =>
                        void saveItem({ ...draft, archived: !draft.archived })
                      }
                    >
                      {t(draft.archived ? "Reopen" : "Archive")}
                    </button>
                  )}
                  {draft.id && (
                    <button
                      type="button"
                      onClick={() =>
                        openItem({
                          ...draft,
                          id: "",
                          version: 0,
                          content_version: 0,
                          task_id: undefined,
                          status: "draft",
                          title: draft.title + " (copy)",
                        })
                      }
                    >
                      {t("Copy item")}
                    </button>
                  )}
                  {draft.id && (
                    <button
                      type="button"
                      onClick={() => void saveItem({ ...draft, deleted: true })}
                    >
                      {t("Delete")}
                    </button>
                  )}
                </div>
              </fieldset>
            </form>
            {draft.task_id ? (
              <button
                onClick={() => {
                  const task = board.data?.tasks.find(
                    (x) => x.id === draft.task_id,
                  );
                  if (task) openTask(task);
                }}
              >
                {t("View task")}
              </button>
            ) : (
              draft.id && (
                <button
                  disabled={itemDisabled}
                  onClick={() => setTaskItem(draft)}
                >
                  {t("Convert to task")}
                </button>
              )
            )}
          </aside>
        )}
      </div>
      {taskItem && (
        <TaskForm
          account={account}
          project={project.id}
          projects={[project]}
          item={taskItem}
          t={t}
          onClose={() => setTaskItem(null)}
          onCreated={(task) => {
            setTaskItem(null);
            board.refresh();
            openTask(task);
          }}
        />
      )}
      {collectionDraft && (
        <TaskModal onClose={() => setCollectionDraft(null)}>
          <form
            className="tf-modal"
            role="dialog"
            aria-modal="true"
            aria-label={t("Collection")}
            onSubmit={(e) => {
              e.preventDefault();
              void save("collections", collectionDraft).then((ok) => {
                if (ok) setCollectionDraft(null);
              });
            }}
          >
            <h2>{t("Collection")}</h2>
            <label>
              {t("Name")}
              <input
                required
                value={collectionDraft.name}
                onChange={(e) =>
                  setCollectionDraft({
                    ...collectionDraft,
                    name: e.target.value,
                  })
                }
              />
            </label>
            <label>
              {t("Description")}
              <textarea
                value={collectionDraft.description}
                onChange={(e) =>
                  setCollectionDraft({
                    ...collectionDraft,
                    description: e.target.value,
                  })
                }
              />
            </label>
            <div className="tf-toolbar">
              <button type="button" onClick={() => setCollectionDraft(null)}>
                {t("Cancel")}
              </button>
              <button className="tf-primary" disabled={!canEdit || busy}>
                {t("Save")}
              </button>
              {collectionDraft.id && (
                <button
                  type="button"
                  disabled={!canEdit || busy}
                  onClick={() =>
                    void save("collections", {
                      ...collectionDraft,
                      deleted: true,
                    }).then((ok) => {
                      if (ok) {
                        setCollection("");
                        setCollectionDraft(null);
                      }
                    })
                  }
                >
                  {t("Delete")}
                </button>
              )}
              {collectionDraft.id && (
                <button
                  type="button"
                  disabled={!canEdit || busy}
                  onClick={() =>
                    void save("copy-collection", {
                      id: collectionDraft.id,
                      version: collectionDraft.version,
                    }).then((ok) => {
                      if (ok) setCollectionDraft(null);
                    })
                  }
                >
                  {t("Copy collection")}
                </button>
              )}
            </div>
          </form>
        </TaskModal>
      )}
      <input
        ref={importPicker}
        hidden
        type="file"
        accept="application/json,.json"
        aria-label={t("Import planning")}
        onChange={async (e) => {
          const file = e.target.files?.[0];
          if (!file) return;
          try {
            if (file.size > 8 * 1024 * 1024)
              throw new Error(t("File is too large"));
            await save("import", JSON.parse(await file.text()));
          } catch (e) {
            setError(String(e));
          }
          e.target.value = "";
        }}
      />
      {actionsOpen && (
        <ActionMenu
          label={t("More")}
          anchor={actionsButton}
          onClose={(restore) => {
            setActionsOpen(false);
            if (restore) actionsButton.current?.focus();
          }}
        >
          {canEdit && (
            <button
              role="menuitem"
              onClick={() => {
                setActionsOpen(false);
                setExtraction({ request: crypto.randomUUID(), markdown: "" });
              }}
            >
              <ListTodo size={15} />
              {t("Extract as items")}
            </button>
          )}
          <button role="menuitem" onClick={() => void exportPlanning()}>
            <Download size={15} />
            {t("Export")}
          </button>
          <button role="menuitem" onClick={() => void exportPlanning(true)}>
            <Download size={15} />
            {t("Export Markdown")}
          </button>
          {canEdit && (
            <button
              role="menuitem"
              onClick={() => {
                setActionsOpen(false);
                importPicker.current?.click();
              }}
            >
              <Upload size={15} />
              {t("Import planning")}
            </button>
          )}
        </ActionMenu>
      )}
      {extraction && (
        <TaskModal onClose={() => setExtraction(null)}>
          <form
            className="tf-modal"
            role="dialog"
            aria-modal="true"
            aria-label={t("Extract as items")}
            onSubmit={(e) => {
              e.preventDefault();
              void save("extract-items", {
                request_id: extraction.request,
                markdown: extraction.markdown,
                collection_id: collection.split(",")[0] || "",
              }).then((ok) => {
                if (ok) setExtraction(null);
              });
            }}
          >
            <h2>{t("Extract as items")}</h2>
            <label>
              {t("Markdown checklist")}
              <textarea
                autoFocus
                required
                rows={10}
                value={extraction.markdown}
                onChange={(e) =>
                  setExtraction({ ...extraction, markdown: e.target.value })
                }
              />
            </label>
            <p>
              {t(
                "Checklist extraction creates planning items. It does not start tasks.",
              )}
            </p>
            <ul>
              {[
                ...extraction.markdown.matchAll(
                  /^\s*[-*+]\s+\[[ xX]\]\s+(.+)$/gm,
                ),
              ].map((match, index) => (
                <li key={index}>{match[1]}</li>
              ))}
            </ul>
            {error && <p role="alert">{error}</p>}
            <div className="tf-toolbar">
              <button type="button" onClick={() => setExtraction(null)}>
                {t("Cancel")}
              </button>
              <button disabled={!canEdit || busy}>{t("Create items")}</button>
            </div>
          </form>
        </TaskModal>
      )}
    </main>
  );
}
