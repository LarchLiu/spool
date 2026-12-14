// 只负责等级展示；实际目录与取值映射由调用方提供。
export function ModelEffort({ label, title, ariaLabel, names, index, disabled = false, onChange, captions = [names[0], names.at(-1)] }: {
  label: string; title?: string; ariaLabel: string; names: string[]; index: number; disabled?: boolean;
  onChange: (index: number) => void; captions?: (string | undefined)[];
}) {
  return <>
    <strong className="effort-heading" title={title}>{label}</strong>
    <div className="effort-track">
      <input aria-label={ariaLabel} aria-valuetext={label} type="range" min={0} max={Math.max(0, names.length - 1)} value={index}
        disabled={disabled || names.length < 2} onChange={event => onChange(Number(event.target.value))}
        style={{ background: `linear-gradient(to right,#369bea ${names.length < 2 ? 100 : (index / (names.length - 1)) * 100}%,var(--track) 0)` }} />
      <div className="effort-ticks" aria-hidden="true">
        {names.map((_, tick) => <i key={tick} className={tick === index ? "selected" : undefined} />)}
      </div>
    </div>
    <div className="effort-caption"><span>{captions[0]}</span><span>{captions[1]}</span></div>
  </>;
}
