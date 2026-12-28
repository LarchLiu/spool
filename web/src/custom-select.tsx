import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown } from "lucide-react";
import { selectPopupLayout } from "./custom-select-layout.js";

export type SelectOption = {
  value: string;
  label: string;
  description?: string;
  disabled?: boolean;
  icon?: ReactNode;
};

export function CustomSelect({
  value,
  options,
  label,
  disabled = false,
  onChange,
  iconOnly = false,
  maxVisibleOptions,
  menuClassName,
}: {
  value: string;
  options: readonly SelectOption[];
  label: string;
  disabled?: boolean;
  onChange: (value: string) => void;
  iconOnly?: boolean;
  maxVisibleOptions?: number;
  menuClassName?: string;
}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLUListElement>(null);
  const initial = useRef("selected");
  const search = useRef({ text: "", time: 0 });
  const id = useId();
  const selected = options.find((option) => option.value === value);
  const blocked = () => disabled || !!trigger.current?.matches(":disabled");
  const focusOption = (option: HTMLElement | undefined) => {
    if (!option || !menu.current) return;
    option.focus({ preventScroll: true });
    const list = menu.current;
    if (option.offsetTop < list.scrollTop) list.scrollTop = option.offsetTop;
    else if (
      option.offsetTop + option.offsetHeight >
      list.scrollTop + list.clientHeight
    )
      list.scrollTop =
        option.offsetTop + option.offsetHeight - list.clientHeight;
  };
  const enabledOptions = () => [
    ...(menu.current?.querySelectorAll<HTMLButtonElement>(
      '[role="option"]:not(:disabled)',
    ) ?? []),
  ];
  const close = (restoreFocus = false) => {
    setOpen(false);
    if (restoreFocus) trigger.current?.focus({ preventScroll: true });
  };

  useLayoutEffect(() => {
    if (!open || !trigger.current || !menu.current) return;
    const button = trigger.current;
    const list = menu.current;
    // A popover escapes clipped settings cards and stays above a modal dialog.
    // Keeping the portal inside that dialog also supports older WebViews.
    list.showPopover?.();
    const update = () => {
      const anchor = button.getBoundingClientRect();
      const visible = window.visualViewport;
      const view = {
        x: visible?.offsetLeft ?? 0,
        y: visible?.offsetTop ?? 0,
        width: visible?.width ?? innerWidth,
        height: visible?.height ?? innerHeight,
      };
      if (
        button.matches(":disabled") ||
        !anchor.width ||
        !anchor.height ||
        anchor.bottom <= view.y ||
        anchor.top >= view.y + view.height
      ) {
        setOpen(false);
        return;
      }
      // Measure at the final width so wrapped directory names and descriptions
      // count toward the five visible entries rather than being clipped mid-row.
      const minimumWidth = iconOnly ? 300 : undefined;
      const placement = selectPopupLayout(
        anchor,
        view,
        options.length,
        minimumWidth,
      );
      let preferredHeight: number | undefined;
      if (maxVisibleOptions && maxVisibleOptions > 0) {
        list.style.width = `${placement.width}px`;
        const style = getComputedStyle(list);
        preferredHeight =
          parseFloat(style.paddingTop) +
          parseFloat(style.paddingBottom) +
          parseFloat(style.borderTopWidth) +
          parseFloat(style.borderBottomWidth);
        for (const item of [...list.children].slice(0, maxVisibleOptions))
          preferredHeight += item.getBoundingClientRect().height;
      }
      const nextLayout = selectPopupLayout(
        anchor,
        view,
        options.length,
        minimumWidth,
        preferredHeight,
      );
      // Make the menu visible and positioned before focusing the selection.
      // A hidden list cannot receive keyboard focus on its initial opening.
      list.dataset.side = nextLayout.side;
      Object.assign(list.style, {
        left: `${nextLayout.left}px`,
        top: `${nextLayout.top}px`,
        width: `${nextLayout.width}px`,
        maxHeight: `${nextLayout.maxHeight}px`,
        visibility: "visible",
      });
    };
    update();
    const available = enabledOptions();
    focusOption(
      initial.current === "last"
        ? available.at(-1)
        : available.find(
            (option) => option.getAttribute("aria-selected") === "true",
          ) || available[0],
    );
    const observer = new ResizeObserver(update);
    observer.observe(button);
    if (maxVisibleOptions) {
      observer.observe(list);
      // 菜单已受 maxHeight 限制时，文字变高不一定改变外框，仍需重测完整选项。
      for (const item of [...list.children].slice(0, maxVisibleOptions))
        observer.observe(item);
    }
    const disabledObserver = new MutationObserver(update);
    for (
      let parent = button.parentElement;
      parent;
      parent = parent.parentElement
    )
      if (parent instanceof HTMLFieldSetElement)
        disabledObserver.observe(parent, {
          attributes: true,
          attributeFilter: ["disabled"],
        });
    window.addEventListener("resize", update);
    window.addEventListener("scroll", update, true);
    window.visualViewport?.addEventListener("resize", update);
    window.visualViewport?.addEventListener("scroll", update);
    return () => {
      observer.disconnect();
      disabledObserver.disconnect();
      window.removeEventListener("resize", update);
      window.removeEventListener("scroll", update, true);
      window.visualViewport?.removeEventListener("resize", update);
      window.visualViewport?.removeEventListener("scroll", update);
      if (list.hidePopover && list.matches(":popover-open")) list.hidePopover();
    };
  }, [open, options.length, iconOnly, maxVisibleOptions]);

  useEffect(() => {
    if (disabled) setOpen(false);
  }, [disabled]);
  useEffect(() => {
    if (!open) return;
    const dismiss = (event: PointerEvent) => {
      const target = event.target as Node;
      if (!trigger.current?.contains(target) && !menu.current?.contains(target))
        close();
    };
    document.addEventListener("pointerdown", dismiss, true);
    return () => document.removeEventListener("pointerdown", dismiss, true);
  }, [open]);

  const navigate = (event: KeyboardEvent<HTMLElement>) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close(true);
      return;
    }
    if (event.key === "Tab") {
      close(true);
      return;
    }
    const available = enabledOptions();
    const index = available.indexOf(
      document.activeElement as HTMLButtonElement,
    );
    let next =
      event.key === "ArrowDown"
        ? (index + 1) % available.length
        : event.key === "ArrowUp"
          ? (index - 1 + available.length) % available.length
          : event.key === "Home"
            ? 0
            : event.key === "End"
              ? available.length - 1
              : -1;
    if (
      event.key.length === 1 &&
      event.key !== " " &&
      !event.ctrlKey &&
      !event.altKey &&
      !event.metaKey
    ) {
      const text = event.key.toLocaleLowerCase();
      search.current = {
        text:
          event.timeStamp - search.current.time > 700
            ? text
            : search.current.text + text,
        time: event.timeStamp,
      };
      const query = [...search.current.text].every((char) => char === text)
        ? text
        : search.current.text;
      for (let offset = 1; offset <= available.length; offset++) {
        const candidate = (index + offset) % available.length;
        if (
          available[candidate].textContent
            ?.trim()
            .toLocaleLowerCase()
            .startsWith(query)
        ) {
          next = candidate;
          break;
        }
      }
    }
    if (next >= 0) {
      event.preventDefault();
      event.stopPropagation();
      focusOption(available[next]);
    }
  };

  return (
    <div
      className={`custom-select${iconOnly ? " custom-select-icon-only" : ""}`}
    >
      <button
        type="button"
        ref={trigger}
        className="custom-select-trigger"
        aria-label={label}
        aria-describedby={`${id}-value`}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        disabled={disabled || !options.length}
        onClick={() => {
          initial.current = "selected";
          search.current = { text: "", time: 0 };
          setOpen(!open);
        }}
        onKeyDown={(event) => {
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            event.stopPropagation();
            initial.current =
              !selected && event.key === "ArrowUp" ? "last" : "selected";
            search.current = { text: "", time: 0 };
            if (!blocked()) setOpen(true);
          } else if (open) navigate(event);
        }}
      >
        <span id={`${id}-value`} hidden={iconOnly}>
          {selected?.label ?? value}
        </span>
        <ChevronDown size={14} aria-hidden="true" />
      </button>
      {open &&
        trigger.current &&
        createPortal(
          <ul
            ref={menu}
            id={id}
            role="listbox"
            // 菜单内边距和滚动条也应接住鼠标焦点，避免 blur 在选项点击前卸载菜单。
            tabIndex={-1}
            aria-label={label}
            className={`custom-select-menu${menuClassName ? ` ${menuClassName}` : ""}`}
            data-descriptions={
              iconOnly || options.some((option) => option.description)
                ? "true"
                : undefined
            }
            popover="manual"
            style={{ visibility: "hidden" }}
            onKeyDown={navigate}
            onBlur={(event) => {
              if (
                !event.currentTarget.contains(event.relatedTarget) &&
                event.relatedTarget !== trigger.current
              )
                close();
            }}
          >
            {options.map((option) => (
              <li key={option.value} role="none">
                <button
                  type="button"
                  role="option"
                  tabIndex={-1}
                  data-value={option.value}
                  aria-selected={option.value === value}
                  disabled={option.disabled}
                  onClick={() => {
                    if (blocked() || option.disabled) return;
                    close(true);
                    if (option.value !== value) onChange(option.value);
                  }}
                >
                  {option.icon}
                  <span>
                    {option.label}
                    {option.description && (
                      <small className="custom-select-description">
                        {option.description}
                      </small>
                    )}
                  </span>
                  {option.value === value && (
                    <Check size={14} aria-hidden="true" />
                  )}
                </button>
              </li>
            ))}
          </ul>,
          trigger.current.closest("dialog, .tf-modal-backdrop") ||
            document.body,
        )}
    </div>
  );
}
