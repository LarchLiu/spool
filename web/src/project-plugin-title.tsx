import "./project-plugin-title.css";

export function ProjectPluginTitle({
  feature,
  project,
  as: Tag = "div",
}: {
  feature: string;
  project?: string;
  as?: "div" | "h1";
}) {
  return (
    <Tag className="project-plugin-title">
      <span className="project-plugin-feature">{feature}</span>
      {project && (
        <span className="project-plugin-name" title={project}>
          {project}
        </span>
      )}
    </Tag>
  );
}
