import { Children, isValidElement, useRef, type ReactNode } from "react";
import { CustomSelect, type SelectOption } from "../custom-select";
import "./select.css";

// Keep declarative option groups while sharing the application's popup,
// positioning, disabled fieldsets and keyboard navigation.
export function BoardSelect({
  value,
  onChange,
  children,
  disabled,
  required,
  "aria-label": label,
}: {
  value: string;
  onChange: (value: string) => void;
  children: ReactNode;
  disabled?: boolean;
  required?: boolean;
  "aria-label"?: string;
}) {
  const root = useRef<HTMLDivElement>(null);
  const text = (nodes: ReactNode): string =>
    Children.toArray(nodes)
      .map((node) =>
        isValidElement<{ children?: ReactNode }>(node)
          ? text(node.props.children)
          : String(node),
      )
      .join("");
  const options: SelectOption[] = Children.toArray(children).flatMap((node) => {
    if (
      !isValidElement<{
        value?: string;
        children?: ReactNode;
        disabled?: boolean;
      }>(node)
    )
      return [];
    return [
      {
        value: node.props.value ?? text(node.props.children),
        label: text(node.props.children),
        disabled: node.props.disabled,
      },
    ];
  });
  return (
    <div className="tf-select" ref={root}>
      <CustomSelect
        menuClassName="tf-select-menu"
        label={label || ""}
        value={value}
        options={options}
        disabled={disabled}
        onChange={onChange}
      />
      {required && (
        <input
          className="tf-select-validity"
          hidden
          tabIndex={-1}
          aria-hidden="true"
          value={value}
          required
          disabled={disabled}
          onChange={() => {}}
          onInvalid={(event) => {
            event.preventDefault();
            root.current?.querySelector("button")?.focus();
          }}
        />
      )}
    </div>
  );
}
