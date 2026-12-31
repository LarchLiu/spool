import { useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ClipboardList, X } from "lucide-react";
import type { MessageKey, Translator } from "./i18n";
import type { RemoteAgents } from "./remote-agents";
import { byteLength } from "./intelligent-ui/protocol";

const partialCheckHint = "Choose a result and enter a verification basis for each check you started. Unfilled checks are not submitted.";

function BasisInput({ title, value, budget, disabled, t, onChange }: { title: "Verification basis" | "Decision basis"; value: string; budget: number; disabled: boolean; t: Translator; onChange(value: string): void }) {
  const hint = useId();
  const remaining = budget - byteLength(value);
  return <>
    <label>{t(title)}<textarea value={value} disabled={disabled} aria-invalid={remaining < 0 ? true : undefined} aria-describedby={hint} onChange={event => onChange(event.target.value)} /></label>
    <p id={hint} className={remaining < 0 ? "error" : undefined} role={remaining < 0 ? "alert" : undefined}>{remaining < 0 ? t("meetings.labelTooLong", { count: budget }) : t("{count} UTF-8 bytes remaining", { count: remaining })}</p>
  </>;
}

type Submission = { submission_id: string; item_id: string; item_revision: number; request: { candidate_id: string } };
type Check = { check_id: string; description: string; sources: string[]; status: string; confirmed_by?: string };
type Page<T> = { items: T[]; next?: number };
type Confirmation = { confirmation_id: string; source: string; confirmed_by: string; request: { checks: { check_id: string; status: string; basis: string }[] } };
type Decision = { acceptance_id: string; source: string; decided_by: string; current: boolean; request: { decision: string; reason: string } };
type Review = {
  submission: Submission;
  candidate: { candidate_id: string; head?: string; tree?: string; digest?: string; immutable: boolean; identity_verified: boolean };
  spec: { goal: string; acceptance: string };
  review: { review_version: string; current: boolean; human_eligible: boolean; ordinary_eligible: boolean; verification: string; reasons: string[]; required_checks: Check[] };
  decisions: Page<Decision>;
  confirmations?: Page<Confirmation>;
  acceptance_state?: string;
  handed_back?: boolean;
};

export function WorkAcceptanceControl({ remote, t }: { remote: RemoteAgents; t: Translator }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <div className="remote-calls-control">
    <button type="button" ref={trigger} aria-haspopup="dialog" onClick={() => setOpen(true)}><ClipboardList size={14} aria-hidden="true" />{t("Work acceptance")}</button>
    {open && <WorkAcceptanceDialog key={remote.contextKey} remote={remote} t={t} close={() => { setOpen(false); requestAnimationFrame(() => trigger.current?.focus()); }} />}
  </div>;
}

function WorkAcceptanceDialog({ remote, t, close }: { remote: RemoteAgents; t: Translator; close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const alive = useRef(false);
  const [items, setItems] = useState<Submission[]>([]);
  const [next, setNext] = useState(0);
  const [value, setValue] = useState<Review>();
  const [drafts, setDrafts] = useState<Record<string, { status: string; basis: string }>>({});
  const [reason, setReason] = useState("");
  const [risk, setRisk] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const retry = useRef<{ key: string; id: string } | undefined>(undefined);
  async function run(action: () => Promise<void>) {
    setBusy(true); setError("");
    try { await action(); } catch (error) { if (alive.current) setError(error instanceof Error ? error.message : String(error)); }
    finally { if (alive.current) setBusy(false); }
  }
  async function list(after = 0) {
    const page = await remote.work<{ items: Submission[]; next?: number }>({ operation: "list", ...(after ? { after } : {}) });
    if (alive.current) { setItems(after ? old => [...old, ...page.items] : page.items); setNext(page.next ?? 0); }
  }
  async function review(id: string) {
    const data = await remote.work<Review>({ operation: "review", submission_id: id });
    if (alive.current) { setValue(data); setRisk(false); }
  }
  useEffect(() => {
    alive.current = true; dialog.current?.showModal(); void run(() => list());
    return () => { alive.current = false; dialog.current?.close(); };
  }, []);
  async function mutate(fields: Record<string, unknown>) {
    if (!value) return;
    const request = { submission_id: value.submission.submission_id, review_version: value.review.review_version, ...fields };
    const key = JSON.stringify(request);
    if (retry.current?.key !== key) retry.current = { key, id: crypto.randomUUID() };
    await remote.work({ ...request, request_id: retry.current.id });
    retry.current = undefined;
    if (alive.current) { setDrafts({}); await review(value.submission.submission_id); }
  }
  async function history(kind: "confirmations" | "decisions") {
    if (!value) return;
    const page = await remote.work<Page<Confirmation | Decision>>({ operation: kind, submission_id: value.submission.submission_id, after: value[kind]?.next });
    if (alive.current) setValue(old => old ? { ...old, [kind]: { items: [...(old[kind]?.items ?? []), ...page.items], next: page.next } } : old);
  }
  const checks = value?.review.required_checks ?? [];
  const started = checks.filter(check => drafts[check.check_id]?.status || drafts[check.check_id]?.basis);
  const validChecks = started.length > 0 && started.every(check => {
    const draft = drafts[check.check_id];
    return (draft.status === "failed" || draft.status === "passed" && check.sources.includes("human_confirmed")) && !!draft.basis.trim() && byteLength(draft.basis) <= 256;
  });
  const validReason = reason.trim().length > 0 && byteLength(reason) <= 512;
  return createPortal(<dialog ref={dialog} className="remote-calls-dialog" aria-label={t("Work acceptance")} onCancel={event => { event.preventDefault(); close(); }} onSubmit={event => { event.preventDefault(); event.stopPropagation(); }}>
    <div className="dialog-heading"><h2>{t("Work acceptance")}</h2><button type="button" className="icon" aria-label={t("Close")} onClick={close}><X size={18} /></button></div>
    <div className="remote-calls-body">
      {error && <p className="error" role="alert">{error}</p>}
      {!value ? <div className="remote-calls-list">
        {!items.length && !busy && <p>{t("No submitted candidates")}</p>}
        {items.map(item => <button type="button" key={item.submission_id} disabled={busy} onClick={() => void run(() => review(item.submission_id))}>{item.item_id} · {item.item_revision} · {item.request.candidate_id}</button>)}
        {!!next && <button type="button" disabled={busy} onClick={() => void run(() => list(next))}>{t("Load more")}</button>}
      </div> : <article className="remote-agent-task">
        <button type="button" disabled={busy} onClick={() => { setValue(undefined); setDrafts({}); setReason(""); }}>{t("Back")}</button>
        <h3>{value.spec.goal}</h3><p>{value.spec.acceptance}</p>
        <p>{t("Candidate")}: {value.candidate.candidate_id}</p><p>{value.candidate.head || value.candidate.digest} {value.candidate.tree}</p>
        <p role="status">{t(value.review.current ? "Current submission" : "Expired submission")} · {t(value.review.verification === "human_confirmed" ? "Human confirmed" : "Unverified")}</p>
        {value.acceptance_state && <p role="status">{t(({ pending_acceptance: "Pending acceptance", rework: "Rework required", accepted: "Candidate accepted", accepted_unverified: "Candidate accepted with unverified risk", expired_submission: "Expired submission" } as Record<string, MessageKey>)[value.acceptance_state] ?? "Pending acceptance")}</p>}
        {value.handed_back && <p>{t("The turn ended without completing acceptance. You can take over here; no execution was restarted.")}</p>}
        {value.review.reasons.length > 0 && <ul>{value.review.reasons.map(reason => <li key={reason}>{reason}</li>)}</ul>}
        <p>{t("Confirm checks against this exact candidate. Confirmation does not run tools.")}</p>
        {!checks.length && <p>{t("Required check contract is missing")}</p>}
        {checks.map(check => <fieldset key={check.check_id} disabled={busy || !value.review.current}>
          <legend>{check.description} · {check.check_id}</legend><p>{check.status} {check.confirmed_by}</p>
          <label>{t("Check result")}<select value={drafts[check.check_id]?.status ?? ""} onChange={event => setDrafts(old => ({ ...old, [check.check_id]: { basis: old[check.check_id]?.basis ?? "", status: event.target.value } }))}><option value="">—</option>{check.sources.includes("human_confirmed") && <option value="passed">{t("Passed")}</option>}<option value="failed">{t("Failed")}</option></select></label>
          <BasisInput title="Verification basis" budget={256} value={drafts[check.check_id]?.basis ?? ""} disabled={busy || !value.review.current} t={t} onChange={basis => setDrafts(old => ({ ...old, [check.check_id]: { status: old[check.check_id]?.status ?? "", basis } }))} />
        </fieldset>)}
        {checks.length > 0 && <p>{t(partialCheckHint)}</p>}
        <button type="button" disabled={busy || !value.review.current || !validChecks} onClick={() => void run(() => mutate({ operation: "confirm_checks", checks: started.map(check => ({ check_id: check.check_id, ...drafts[check.check_id] })) }))}>{t("Record check confirmation")}</button>
        <BasisInput title="Decision basis" budget={512} value={reason} disabled={busy} t={t} onChange={setReason} />
        {!value.review.ordinary_eligible && <label><input type="checkbox" checked={risk} disabled={busy} onChange={event => setRisk(event.target.checked)} />{t("I accept the unverified candidate risk. Required checks and known failures cannot be skipped.")}</label>}
        <div className="remote-agent-actions">
          <button type="button" disabled={busy || !value.review.current || !validReason} onClick={() => void run(() => mutate({ operation: "decide", decision: "reject", reason }))}>{t("Request rework")}</button>
          <button type="button" disabled={busy || !validReason || !value.review.human_eligible || !value.review.ordinary_eligible && !risk} onClick={() => void run(() => mutate({ operation: "decide", decision: value.review.ordinary_eligible ? "accept" : "accept_unverified", reason, ...(!value.review.ordinary_eligible ? { accept_unverified_risk: true } : {}) }))}>{t("Accept candidate")}</button>
          <button type="button" disabled={busy} onClick={() => void run(() => review(value.submission.submission_id))}>{t("Refresh")}</button>
        </div>
        {value.confirmations?.items.map(confirmation => <div key={confirmation.confirmation_id}><p>{confirmation.source} · {confirmation.confirmed_by}</p>{confirmation.request.checks.map(check => <p key={check.check_id}>{check.check_id} · {check.status}: {check.basis}</p>)}</div>)}
        {!!value.confirmations?.next && <button type="button" disabled={busy} onClick={() => void run(() => history("confirmations"))}>{t("Load more")} · {t("Verification basis")}</button>}
        {value.decisions.items.map(decision => <p key={decision.acceptance_id}>{decision.request.decision} · {decision.source} · {decision.decided_by} · {t(decision.current ? "Current submission" : "Expired submission")}: {decision.request.reason}</p>)}
        {!!value.decisions.next && <button type="button" disabled={busy} onClick={() => void run(() => history("decisions"))}>{t("Load more")} · {t("Decision basis")}</button>}
      </article>}
    </div>
  </dialog>, document.body);
}
