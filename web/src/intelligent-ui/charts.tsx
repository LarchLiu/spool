import { useState } from "react";
import { translator } from "../i18n.js";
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
const palette = [
  "var(--color-primary)",
  "#32877d",
  "#7384c9",
  "#c89536",
  "#aa699a",
  "#609751",
  "#418cbc",
  "#be626f",
];

function validText(text: unknown, max: number): text is string {
  return (
    typeof text === "string" && text.length <= max && text.trim().length > 0
  );
}

function validData(kind: Kind, data: readonly Datum[]) {
  const limit = kind === "pie" ? palette.length : 48;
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
}: PlotProps & { locale: Locale }) {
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
                stroke={palette[i]}
                fill="none"
                strokeWidth="50"
                opacity={!selected || label === selected ? 1 : 0.55}
                onPointerEnter={() => select(label)}
                onClick={() => select(label)}
              />
            ),
        )}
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
            <span aria-hidden="true" style={{ backgroundColor: palette[i] }} />
            <span>{label}</span>
            <strong>{display}</strong>
            <span>{percent.format(share)}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
