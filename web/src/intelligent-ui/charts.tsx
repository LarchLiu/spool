import { useId, useLayoutEffect, useRef, useState } from "react";
import { translator } from "../i18n.js";
import { useAppearance } from "../appearance";
import { chartPalette } from "../generated/chart-palette";
import { contrastRatio } from "../palette-color";
import type { Locale } from "../preferences.js";
import "./charts.css";

type Datum = { label: string; value: number };
export type ChartProps = {
  title: string;
  data: readonly Datum[];
  unit?: string;
  /** Supplied by the host, outside the guest component contract. */
  locale?: Locale;
};

type Kind = "bar" | "line" | "pie";

function validText(text: unknown, max: number): text is string {
  return (
    typeof text === "string" && text.length <= max && text.trim().length > 0
  );
}

function validData(kind: Kind, data: readonly Datum[]) {
  const limit = kind === "pie" ? chartPalette.light.length : 48;
  if (!Array.isArray(data) || data.length > limit) return false;
  const labels = new Set<string>();
  for (const point of data) {
    if (!validText(point?.label, 80) || labels.has(point.label.trim()))
      return false;
    if (!Number.isFinite(point.value) || (kind === "pie" && point.value < 0))
      return false;
    labels.add(point.label.trim());
  }
  return true;
}

export function BarChart(props: ChartProps) {
  return <Chart {...props} kind="bar" />;
}

export function LineChart(props: ChartProps) {
  return <Chart {...props} kind="line" />;
}

export function PieChart(props: ChartProps) {
  return <Chart {...props} kind="pie" />;
}

function Chart({
  kind,
  data,
  title,
  unit = "",
  locale = "en",
}: ChartProps & { kind: Kind }) {
  const [selected, setSelected] = useState<string>();
  // 空数据和暂时无效的数据渲染期间仍保留分类身份。
  const committedSlots = useRef(new Map<string, number>());
  const t = translator(locale);
  if (
    !validText(title, 160) ||
    (unit !== "" && !validText(unit, 16)) ||
    !validData(kind, data)
  ) {
    return <div role="status">{t("Invalid chart data")}</div>;
  }
  // Normalize before summing or subtracting so even opposite finite extremes fit.
  const scale = Math.max(0, ...data.map((point) => Math.abs(point.value)));
  const format = new Intl.NumberFormat(locale, {
    maximumSignificantDigits: 17,
  });
  const points = data.map(({ label, value }) => ({
    label,
    ratio: scale ? value / scale : 0,
    display: format.format(value) + (unit ? " " + unit : ""),
  }));
  const match = points.find((point) => point.label === selected);
  const active = match ?? points.at(-1);

  return (
    <figure className="ui-chart" aria-label={title}>
      <figcaption>{title}</figcaption>
      {!active || (kind === "pie" && !scale) ? (
        <div role="status">{t("No chart data")}</div>
      ) : kind === "pie" ? (
        <Pie
          points={points}
          selected={match?.label}
          select={setSelected}
          locale={locale}
          committedSlots={committedSlots}
        />
      ) : (
        <>
          <div className="ui-chart-reading">
            {active.label} <strong>{active.display}</strong>
          </div>
          <Plot
            kind={kind}
            points={points}
            selected={active.label}
            select={setSelected}
          />
        </>
      )}
    </figure>
  );
}

type PlotProps = {
  points: { label: string; ratio: number; display: string }[];
  selected?: string;
  select: (label: string) => void;
};

function Plot({
  kind,
  points,
  selected,
  select,
}: PlotProps & { kind: "bar" | "line" }) {
  const values = points.map((point) => point.ratio);
  const top = Math.max(0, ...values);
  const bottom = Math.min(0, ...values);
  const y = (ratio: number) =>
    top === bottom ? 50 : ((top - ratio) / (top - bottom)) * 100;
  const zero = y(0);
  const step = 100 / points.length;
  const coordinates = points.map(({ ratio }, i) => ({
    x: (i + 0.5) * step,
    y: y(ratio),
  }));
  return (
    <div className="ui-chart-scroll">
      <div className="ui-chart-plot" style={{ minWidth: points.length * 43 }}>
        <svg aria-hidden="true" width="100%" height="156">
          {[0, 25, 50, 75, 100].map((tick) => (
            <line
              key={tick}
              x2="100%"
              y1={tick + "%"}
              y2={tick + "%"}
              stroke="var(--line)"
            />
          ))}
          <line
            x2="100%"
            y1={zero + "%"}
            y2={zero + "%"}
            stroke="var(--muted)"
          />
          {kind === "line" &&
            coordinates
              .slice(1)
              .map((end, i) => (
                <line
                  key={i}
                  x1={coordinates[i].x + "%"}
                  y1={coordinates[i].y + "%"}
                  x2={end.x + "%"}
                  y2={end.y + "%"}
                  stroke="var(--color-primary)"
                  strokeWidth="2.5"
                />
              ))}
          {coordinates.map(({ x, y: position }, index) => {
            const point = points[index];
            const current = point.label === selected;
            if (kind === "line" || position === zero) {
              return (
                <circle
                  key={point.label}
                  cx={x + "%"}
                  cy={position + "%"}
                  r={current ? 6 : 4}
                  fill="var(--color-primary)"
                  stroke="var(--surface)"
                  strokeWidth="1.5"
                />
              );
            }
            return (
              <rect
                key={point.label}
                x={x - step * 0.29 + "%"}
                width={step * 0.58 + "%"}
                y={Math.min(position, zero) + "%"}
                height={Math.abs(position - zero) + "%"}
                rx="3"
                fill="var(--color-primary)"
                opacity={current ? 1 : 0.66}
              />
            );
          })}
        </svg>
        {points.map(({ label, display }) => (
          <button
            key={label}
            type="button"
            aria-pressed={label === selected}
            aria-label={label + " · " + display}
            onPointerEnter={() => select(label)}
            onFocus={() => select(label)}
            onClick={() => select(label)}
          >
            <span>{label}</span>
            <strong>{display}</strong>
          </button>
        ))}
      </div>
    </div>
  );
}

function Pie({
  points,
  selected,
  select,
  locale,
  committedSlots,
}: PlotProps & {
  locale: Locale;
  committedSlots: { current: Map<string, number> };
}) {
  const patternID = useId().replaceAll(":", "");
  const snapshot = useAppearance();
  const palette = chartPalette[snapshot.theme];
  const textures =
    snapshot.moreContrast ||
    snapshot.system.forcedColors ||
    palette.some(
      (color) => contrastRatio(color, snapshot.palette.colors["--surface"]) < 3,
    );
  const labels = new Set(points.map((point) => point.label));
  const slots = new Map(
    [...committedSlots.current].filter(([label]) => labels.has(label)),
  );
  const used = new Set(slots.values());
  for (const { label } of points) {
    if (slots.has(label)) continue;
    const slot = palette.findIndex((_, index) => !used.has(index));
    slots.set(label, slot);
    used.add(slot);
  }
  // 仅在已提交的渲染后记住分类槽；过滤/重排和 UI seed 更新不改变保留分类的身份。
  useLayoutEffect(() => {
    committedSlots.current = slots;
  });
  const total = points.reduce((sum, point) => sum + point.ratio, 0);
  const percent = new Intl.NumberFormat(locale, {
    style: "percent",
    maximumSignificantDigits: 3,
  });
  let offset = 0;
  const slices = points.map((point) => {
    const share = point.ratio / total;
    const start = offset;
    offset += share;
    return { ...point, share, start };
  });
  return (
    <div className="ui-chart-pie">
      <svg viewBox="0 0 104 104" aria-hidden="true">
        <defs>
          {slices.map(({ label }, i) => (
            <pattern
              key={label}
              id={`${patternID}-${i}`}
              width={4 + slots.get(label)!}
              height={4 + slots.get(label)!}
              patternUnits="userSpaceOnUse"
              patternTransform={`rotate(${slots.get(label)! * 22.5})`}
            >
              <path
                d={`M0 0V${4 + slots.get(label)!}`}
                stroke="var(--text)"
                strokeWidth="1"
                opacity="0.28"
              />
            </pattern>
          ))}
        </defs>
        {/* A stroke twice the radius fills each arc to the center, including a full circle. */}
        {slices.map(
          ({ label, start, share }, i) =>
            share > 0 && (
              <circle
                key={label}
                cx="52"
                cy="52"
                r="25"
                transform="rotate(-90 52 52)"
                pathLength="1"
                strokeDasharray={share + " 1"}
                strokeDashoffset={-start}
                stroke={palette[slots.get(label)!]}
                fill="none"
                strokeWidth="50"
                opacity={!selected || label === selected ? 1 : 0.55}
                onPointerEnter={() => select(label)}
                onClick={() => select(label)}
              />
            ),
        )}
        {/* 系列填色是内容身份；同色背景不能让扇区消失，边界和纹理独立使用可读墨色。 */}
        {slices.map(({ label, start, share }, i) => {
          if (!share) return null;
          const at = (fraction: number) => {
            const angle = fraction * 2 * Math.PI - Math.PI / 2;
            return `${52 + 50 * Math.cos(angle)},${52 + 50 * Math.sin(angle)}`;
          };
          const path =
            share === 1
              ? "M52,2A50,50 0 1 1 52,102A50,50 0 1 1 52,2Z"
              : `M52,52L${at(start)}A50,50 0 ${share > 0.5 ? 1 : 0} 1 ${at(start + share)}Z`;
          return (
            <path
              key={label}
              className="ui-chart-pie-boundary"
              d={path}
              fill={textures ? `url(#${patternID}-${i})` : "none"}
              stroke="var(--text)"
              strokeWidth={label === selected ? 2.5 : 1.25}
              vectorEffect="non-scaling-stroke"
              pointerEvents="none"
            />
          );
        })}
      </svg>
      <div className="ui-chart-legend">
        {slices.map(({ label, display, share }, i) => (
          <button
            key={label}
            type="button"
            aria-pressed={label === selected}
            onPointerEnter={() => select(label)}
            onFocus={() => select(label)}
            onClick={() => select(label)}
          >
            <span
              aria-hidden="true"
              style={{
                backgroundColor: palette[slots.get(label)!],
                backgroundImage: textures
                  ? `repeating-linear-gradient(${90 + slots.get(label)! * 22.5}deg, color-mix(in srgb, var(--text) 28%, transparent) 0 1px, transparent 1px ${4 + slots.get(label)!}px)`
                  : "none",
              }}
            />
            <span>{label}</span>
            <strong>{display}</strong>
            <span>{percent.format(share)}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
