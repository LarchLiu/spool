import type { ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import "./config-settings.css";

export function ConfigSection({
  title,
  description,
  icon: Icon,
  action,
  children,
}: {
  title: string;
  description?: string;
  icon: LucideIcon;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <fieldset className="tf-config-section" aria-label={title}>
      <div className="tf-config-section-header">
        <span className="tf-config-section-icon" aria-hidden="true">
          <Icon size={17} />
        </span>
        <div className="tf-config-section-title">
          <h3>{title}</h3>
          {description && <p>{description}</p>}
        </div>
        {action}
      </div>
      {children}
    </fieldset>
  );
}
