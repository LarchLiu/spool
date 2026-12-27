import { useMemo, useState } from "react";
import { classicPalette } from "../generated/palette";
import { auditPaletteColors } from "../palette-audit";

/** 开发态独立审计：既不修改正式偏好，也不悄悄应用建议色。 */
export function PaletteAuditPreview() {
  const [mode, setMode] = useState<"light" | "dark">("light");
  const [enhanced, setEnhanced] = useState(false);
  const rows = useMemo(
    () => auditPaletteColors(classicPalette[mode], { enhanced }),
    [mode, enhanced],
  );
  const failures = rows.filter((row) => !row.passes).length;
  return (
    <details aria-label="P4 经典色板可读性审计">
      <summary>P4 经典色板可读性审计</summary>
      <p>
        本批先无损迁移颜色源。下列不合格项是真实待校准项，不代表已完成视觉验收；建议不会自动写入主题。
      </p>
      <div className="tp-control-row">
        <label>
          审计变体
          <select
            aria-label="审计变体"
            value={mode}
            onChange={(event) =>
              setMode(event.target.value as "light" | "dark")
            }
          >
            <option value="light">light</option>
            <option value="dark">dark</option>
          </select>
        </label>
        <label>
          <input
            type="checkbox"
            checked={enhanced}
            onChange={(event) => setEnhanced(event.target.checked)}
          />
          按增强文字对比度审计
        </label>
      </div>
      <p role="status">
        {rows.length} 组检查，{failures}{" "}
        组待校准。合成前景、最终背景和控件状态分别检查。
      </p>
      <div style={{ overflowX: "auto" }}>
        <table>
          <caption>经典色板登记配色，非完整页面或实机验收</caption>
          <thead>
            <tr>
              <th scope="col">配色角色</th>
              <th scope="col">前景</th>
              <th scope="col">最终背景</th>
              <th scope="col">实际/目标</th>
              <th scope="col">结果与建议</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.id}>
                <th scope="row">{row.id}</th>
                <td>{row.foregroundColor}</td>
                <td>{row.composedBackground}</td>
                <td>
                  {row.ratio.toFixed(2)}:1 / {row.target}:1
                </td>
                <td>
                  {row.passes
                    ? "通过"
                    : `待校准；${row.suggestion ? `建议前景 ${row.suggestion}` : "需要同时调整背景"}`}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </details>
  );
}
