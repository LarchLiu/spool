import { useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ClipboardList, X } from "lucide-react";
import { APIError, newRequestID } from "./api";
import type { MessageKey, Translator } from "./i18n";
import { RemoteCallsDialog, type RemoteAgents, type RemoteCall } from "./remote-agents";
import { groupRemoteCalls } from "./remote-agent-groups";
import type { Chat } from "./types";
import { byteLength } from "./intelligent-ui/protocol";

const partialCheckHint = "Choose a result and enter a verification basis for each check you started. Unfilled checks are not submitted.";

function BasisInput({ title, value, budget, disabled, t, onChange }: { title: "Verification basis" | "Decision basis" | "work.reason" | "Your answer"; value: string; budget: number; disabled: boolean; t: Translator; onChange(value: string): void }) {
  const hint = useId();
  const remaining = budget - byteLength(value);
  return <>
    <label>{t(title)}<textarea value={value} disabled={disabled} aria-invalid={remaining < 0 ? true : undefined} aria-describedby={hint} onChange={event => onChange(event.target.value)} /></label>
    <p id={hint} className={remaining < 0 ? "error" : undefined} role={remaining < 0 ? "alert" : undefined}>{remaining < 0 ? t("meetings.labelTooLong", { count: budget }) : t("{count} UTF-8 bytes remaining", { count: remaining })}</p>
  </>;
}

type Submission = { submission_id: string; item_id: string; item_revision: number; request: { candidate_id: string } };
type TestSpec = { path: string; files?: string[]; cases: { input: string; expected: string }[] };
type CommandSpec = { image: string; argv: string[] };
type Check = { check_id: string; description: string; sources: string[]; status: string; confirmed_by?: string; source?: string; evidence_id?: string; verifier?: string; review_paths?: string[]; test?: TestSpec; command?: CommandSpec };
type RemoteInputProof = { candidate_id: string; input_digest: string; object_count: number; bytes: number };
function SourceInputVerification({ proof, t }: { proof?: RemoteInputProof; t: Translator }) {
  return proof ? <p>{t("Source-host input verification")}: {proof.candidate_id} · {proof.input_digest} · {t("Object count")}: {proof.object_count} · {proof.bytes}</p> : null;
}
type IndependentReview = {
  review_id: string; request: { check_id: string }; source: string; state: string; status: string; reviewer: string;
  model?: string; receiver: string; native_session?: string; native_turn?: string; basis?: string; reason?: string;
  input_digest: string; result_digest?: string; remote_inputs?: RemoteInputProof;
  artifacts: { path: string; source: string; content_digest: string }[];
};
type HostCheck = {
  host_check_id: string; request: { check_id: string }; verifier: string; status: string; source: string; checked_by: string; result_ref: string; reason?: string;
  state?: string; environment?: string; remote_inputs?: RemoteInputProof;
  command?: { spec: CommandSpec; approval_id: string; runtime_digest: string; snapshot_digest: string; file_count: number; bytes: number; exit_code?: number; output_digest?: string; output_bytes: number; cleanup_confirmed: boolean };
  test?: {
    approval_id: string; engine_digest: string; artifacts: { path: string; content_digest: string }[];
    cases: { index: number; exit_status: string; status: string; output_digest?: string }[];
  };
};
function evidenceLabel(source?: string): MessageKey {
  if (source === "independent_review") return "Independent review";
  return source === "host_verified" ? "Host verified" : source === "human_confirmed" ? "Human confirmed" : source === "verified" ? "Verified evidence" : "Unverified";
}
type CheckRead = {
  check_read_id: string; source: string; verification: string; read_by: string; read_turn: string; read_agent: string;
  execution: { server: string; task_id?: string; turn_id: string }; source_chat: string; source_session?: string; source_turn?: string; source_agent: string;
  tool_id: string; reported_status: string; reported_exit_code?: number; fingerprint: string;
  remote?: { share_id: string; share_revision: number; snapshot_digest: string };
};
type Rework = {
  rework_id: string; target: { server?: string; task_id: string; turn_id: string }; state: string; resolved: boolean; replacement_recorded: boolean;
  cause: { acceptance_id: string; candidate_id: string; execution?: { server: string; task_id: string; turn_id: string }; reason: string; source: string; decided_by: string; head?: string; tree?: string; digest?: string;
    required_checks: { check_id: string; status: string; source?: string; evidence_id?: string }[] };
};
type Page<T> = { items: T[]; next?: number };
type WorkAction = { kind: string; owner?: string; item_id?: string; submission_id?: string; server?: string; task_id?: string; turn_id?: string; attention_id?: string };
type WorkLifecycle = { state: string; version: number; turn_id?: string };
type WorkQuestion = { attention_id: string; item_id: string; item_revision: number; server?: string; task_id?: string; turn_id?: string; question: string; options?: string[]; state: string; saved_answer?: { revision: number; text: string; option?: number } };
type WorkMandate = { mandate_id: string; version: number; state: string; expires_at: number; max_attempts: number; attempts_used: number; max_active_seconds: number; spent_active_seconds: number; reason?: string; turn_id?: string };
type AutoRecoveryLimits = { min_attempts: number; max_attempts: number; min_active_seconds: number; max_active_seconds: number; min_expires_seconds: number; max_expires_seconds: number };
type AutoRecovery = { mandate?: WorkMandate; can_authorize: boolean; can_revoke: boolean; read_only_reason?: string; limits: AutoRecoveryLimits; attempts: { attempt_id: string; source_turn: string; state: string; turn_id?: string; reason?: string }[]; complete: boolean };
type AutoRecoveryOperation = "authorize_auto_recovery" | "revoke_auto_recovery";
type AutoRecoveryMutation = { state: string; mandate: WorkMandate; details?: WorkDetails };
type AutoRecoveryBudget = { max_attempts: string; max_active_seconds: string; expires_in_seconds: string };
const defaultAutoRecoveryBudget: AutoRecoveryBudget = { max_attempts: "1", max_active_seconds: "1800", expires_in_seconds: "86400" };
function validAutoRecoveryBudget(budget: AutoRecoveryBudget, limits: AutoRecoveryLimits | undefined) {
  if (!limits) return false;
  return ([ [budget.max_attempts, limits.min_attempts, limits.max_attempts], [budget.max_active_seconds, limits.min_active_seconds, limits.max_active_seconds], [budget.expires_in_seconds, limits.min_expires_seconds, limits.max_expires_seconds] ] as const)
    .every(([value, min, max]) => /^\d+$/.test(value) && Number.isSafeInteger(Number(value)) && Number.isSafeInteger(min) && Number.isSafeInteger(max) && min > 0 && max >= min && Number(value) >= min && Number(value) <= max);
}
function canAuthorizeAutoRecovery(details: WorkDetails, readOnly: boolean) {
  return !readOnly && details.complete === true && validLifecycle(details.lifecycle) && details.lifecycle.state === "active" && !!details.recovery_version && details.auto_recovery?.can_authorize === true;
}
function canRevokeAutoRecovery(auto: AutoRecovery | undefined) {
  return auto?.can_revoke === true && !!auto.mandate?.mandate_id && Number.isSafeInteger(auto.mandate.version) && auto.mandate.version >= 0;
}
function autoRecoveryState(state: string, t: Translator) {
  return ["authorized", "active", "revoked", "expired", "exhausted", "needs_attention"].includes(state) ? t(`work.autoRecovery.state.${state}` as MessageKey) : `${t("work.stage.unknown")} · ${state}`;
}
function AutoRecoveryReceipt({ result, t }: { result: AutoRecoveryMutation; t: Translator }) {
  return <><p role="status">{t("work.autoRecovery.receipt")}: {autoRecoveryState(result.state, t)}</p><p>{t("work.autoRecovery.mandate")}: {result.mandate.mandate_id} · {result.mandate.version}{result.mandate.turn_id && ` · ${result.mandate.turn_id}`}</p></>;
}
type WorkDetails = {
  overview: WorkOverview; spec: { goal: string; scope: string; acceptance: string; constraints?: string; required_checks?: Check[] };
  lifecycle: WorkLifecycle; recovery_version: string; complete: boolean; can_continue: boolean; can_pause: boolean; can_end: boolean;
  can_save_answer: boolean; can_check: boolean; read_only_reason?: string; auto_recovery?: AutoRecovery;
  remaining: { item_id: string; item_revision: number; deliverable: string; server: string; project_id: string; agent: string; workspace_id?: string }[];
  retained: { item_id: string; submission_id: string; candidate_id: string; state: string; verification: string }[];
  blockers: WorkAction[]; questions: WorkQuestion[];
};
type RecoveryOperation = "continue" | "pause" | "end";
function recoveryEligible(details: WorkDetails, readOnly: boolean, supported: boolean) {
  return supported && !readOnly && validLifecycle(details.lifecycle) && !!details.recovery_version;
}
function recoveryAllowed(details: WorkDetails, operation: RecoveryOperation | "check" | "save_answer", readOnly: boolean, supported: boolean) {
  // 只有启动新回合要求完整事实；保护性操作和精确问题补答遵循服务器资格。
  return recoveryEligible(details, readOnly, supported) && (operation !== "continue" || details.complete === true) && details[`can_${operation}`] === true;
}
type WorkMutation = { recovery_id?: string; turn_id?: string; state: string; details: WorkDetails };
function lifecycleLabel(lifecycle: WorkLifecycle | undefined, t: Translator) {
  const state = lifecycle?.state;
  return state === "active" || state === "paused" || state === "ended" ? t(`work.lifecycle.${state}`) : `${t("work.stage.unknown")}${state ? ` · ${state}` : ""}`;
}
function validLifecycle(lifecycle: WorkLifecycle | undefined) {
  return !!lifecycle && ["active", "paused", "ended"].includes(lifecycle.state) && Number.isSafeInteger(lifecycle.version) && lifecycle.version >= 0;
}
type WorkOverview = {
  work_id: string; spec_revision: number; goal: string; primary_stage: string; facts_version: string; complete: boolean; lifecycle?: WorkLifecycle;
  counters: Record<string, number>; required_actions: WorkAction[];
  items: { item_id: string; item_revision: number; deliverable: string; required: boolean; stage: string; submission_id?: string; candidate_id?: string }[];
};
// 仅作呈现：优先级、完成资格和可重叠计数均由服务器计算。
const stages = ["cleanup_unconfirmed", "delivery_failed", "awaiting_approval", "awaiting_answer", "parent_reviewing", "awaiting_review", "rework_required", "failed", "blocked", "unreachable", "stopped", "working", "queued", "waiting", "unassigned", "done", "no_work", "unknown"] as const;
function stageLabel(stage: string, t: Translator) {
  return stages.includes(stage as typeof stages[number]) ? t(`work.stage.${stage}` as MessageKey) : `${t("work.stage.unknown")} · ${stage}`;
}
function conclusionLabel(state: string, t: Translator) {
  return state === "accepted" ? t("Candidate accepted") : state === "accepted_unverified" ? t("Candidate accepted with unverified risk") : state === "pending_acceptance" ? t("Pending acceptance") : stageLabel(state, t);
}
function actionLabel(kind: string, t: Translator) {
  return kind === "replan" || kind === "take_over" ? t(`work.action.${kind}` as MessageKey) : stageLabel(kind, t);
}
function ownerLabel(owner: string, t: Translator) {
  return ["user", "parent_agent", "worker"].includes(owner) ? t(`work.owner.${owner}` as MessageKey) : `${t("work.stage.unknown")} · ${owner}`;
}
function mergeBy<T>(old: T[], incoming: T[], key: (value: T) => string): T[] {
  return [...new Map([...old, ...incoming].map(value => [key(value), value])).values()];
}
type CallNavigation = { onError: (error: unknown) => void; onContext: (value: string) => void; onOpenChat: (chat: Chat) => void };
function WorkSummary({ work, busy, t, review, details, openCall }: { work: WorkOverview; busy: boolean; t: Translator; review(id: string): void; details?: () => void; openCall?: (action: WorkAction) => (() => void) | undefined }) {
  return <article className="remote-agent-task" aria-label={work.goal}>
    <h4>{work.goal}</h4>
    <p>{t("work.reference")}: {work.work_id} · {work.spec_revision}</p>
    <p>{t("work.factsVersion")}: {work.facts_version}</p>
    <p>{t("work.primaryStage")}: {stageLabel(work.primary_stage, t)}</p>
    {work.lifecycle && <p>{t("work.lifecycle")}: {lifecycleLabel(work.lifecycle, t)} · {work.lifecycle.version}{work.lifecycle.turn_id && ` · ${work.lifecycle.turn_id}`}</p>}
    {details && <button type="button" disabled={busy} onClick={details}>{t("work.details")}</button>}
    {work.complete !== true && <p className="error" role="note">{t("work.incomplete")}</p>}
    <h5>{t("work.counters")}</h5>
    <p>{t("work.overlappingCounters")}</p>
    <ul>{Object.entries(work.counters).map(([name, count]) => <li key={name}>{stages.includes(name as typeof stages[number]) ? stageLabel(name, t) : ["total_items", "required_items", "unverified", "required_actions"].includes(name) ? t(`work.counter.${name}` as MessageKey) : name}: {count}</li>)}</ul>
    {!!work.counters.unverified && <p>{t("work.unverifiedRisk")}</p>}
    <h5>{t("work.requiredActions")}</h5>
    {!work.required_actions.length && <p>{t("work.noActions")}</p>}
    <ul>{work.required_actions.map((action, index) => {
      const navigate = openCall?.(action);
      return <li key={index}>
        <p>{actionLabel(action.kind, t)} · {t("work.owner")}: {ownerLabel(action.owner ?? "", t)}</p>
        <p>{t("work.reference")}: {Object.entries(action).filter(([key]) => key !== "kind" && key !== "owner").map(([key, value]) => `${key}=${value}`).join(" · ") || work.work_id}</p>
        {action.submission_id ? <button type="button" disabled={busy} onClick={() => review(action.submission_id!)}>{t("work.reviewAction")}</button> : navigate ? <button type="button" disabled={busy} onClick={navigate}>{t("work.openCall")}</button> : null}
      </li>;
    })}</ul>
    <h5>{t("work.items")}</h5>
    <ul>{work.items.map(item => <li key={item.item_id}>
      <p>{item.deliverable} · {t(item.required ? "work.required" : "Optional")} · {stageLabel(item.stage, t)}</p>
      <p>{t("work.reference")}: item_id={item.item_id} · item_revision={item.item_revision}{item.submission_id && ` · submission_id=${item.submission_id}`}{item.candidate_id && ` · candidate_id=${item.candidate_id}`}</p>
      {item.submission_id && <button type="button" disabled={busy} onClick={() => review(item.submission_id!)}>{t("work.reviewAction")}</button>}
    </li>)}</ul>
  </article>;
}
type Authorization = {
  approval_id: string; origin_turn: string; work_id: string; spec_revision: number; item_id: string; item_revision: number;
  project_name: string; project_id: string; server?: string; server_name?: string; configuration_digest?: string; workspace_id?: string; agent: string; model?: string; reasoning_effort?: string;
  permission_mode: string; input_digest: string; dependency_report_ids?: string[]; deliverable: string; active: boolean; revoked_at?: number; uses: number;
};
type Authorizations = Page<Authorization> & { origin_turn?: string; mode?: "confirm_each" | "paused"; auto_delegate: boolean };
type Confirmation = { confirmation_id: string; source: string; confirmed_by: string; request: { checks: { check_id: string; status: string; basis: string }[] } };
type Decision = { acceptance_id: string; source: string; decided_by: string; current: boolean; request: { decision: string; reason: string } };
type Review = {
  submission: Submission;
  candidate: {
    candidate_id: string; request?: { kind: "git_commit" | "git_worktree" | "files"; paths?: string[]; execution?: { server: string } };
    remote?: { share_id: string; share_revision: number; snapshot_digest: string };
    head?: string; tree?: string; digest?: string; file_count?: number; immutable: boolean; identity_verified: boolean;
  };
  spec: { goal: string; acceptance: string };
  review: { review_version: string; current: boolean; human_eligible: boolean; ordinary_eligible: boolean; verification: string; reasons: string[]; required_checks: Check[] };
  decisions: Page<Decision>;
  confirmations?: Page<Confirmation>;
  host_checks?: Page<HostCheck>;
  check_reads?: Page<CheckRead>;
  independent_reviews?: Page<IndependentReview>;
  reworks?: Page<Rework>;
  acceptance_state?: string;
  handed_back?: boolean;
};

function CandidateIdentity({ candidate, t }: { candidate: Review["candidate"]; t: Translator }) {
  const kind = candidate.request?.kind;
  const label = kind === "git_commit" ? t("Git commit") : kind === "git_worktree" ? t("Git worktree") : kind === "files" ? t("Files") : "";
  return <>
    <p>{t("Candidate")}: {candidate.candidate_id}{label && ` · ${label}`}</p>
    {candidate.remote && <>
      <p>{t("Server")}: {candidate.request?.execution?.server}</p>
      <p>{t("Work share")}: {candidate.remote.share_id} · {candidate.remote.share_revision}</p>
      <p>{t("Snapshot digest")}: {candidate.remote.snapshot_digest}</p>
      <p>{t("Remote identity alone does not verify checks. Source-host checks must verify the exact immutable inputs.")}</p>
    </>}
    {candidate.head && <p>HEAD: {candidate.head}</p>}
    {candidate.tree && <p>{t("Git tree")}: {candidate.tree}</p>}
    {candidate.digest && <p>{t("Digest")}: {candidate.digest}</p>}
    {kind !== "git_commit" && candidate.file_count != null && <p>{t("File count")}: {candidate.file_count}</p>}
    {!!candidate.request?.paths?.length && <p className="remote-call-input">{candidate.request.paths.join("\n")}</p>}
  </>;
}

function recoveryReason(reason: string | undefined, t: Translator) {
  return reason && ["permission_denied", "read_only", "work_ended", "facts_incomplete", "execution_unverified", "admission_pending", "nothing_remaining"].includes(reason)
    ? t(`work.reason.${reason}` as MessageKey) : t("work.notEligible") + (reason ? ` · ${reason}` : "");
}
function WorkAutoRecoveryView({ details, busy, readOnly, t, result, mutate }: { details: WorkDetails; busy: boolean; readOnly: boolean; t: Translator; result?: AutoRecoveryMutation; mutate(operation: AutoRecoveryOperation, fields: Record<string, unknown>): void }) {
  const [confirmation, setConfirmation] = useState<"authorize" | "revoke">();
  const [budget, setBudget] = useState<AutoRecoveryBudget>(defaultAutoRecoveryBudget);
  const auto = details.auto_recovery, mandate = auto?.mandate;
  const authorize = canAuthorizeAutoRecovery(details, readOnly), revoke = canRevokeAutoRecovery(auto);
  const validBudget = validAutoRecoveryBudget(budget, auto?.limits);
  const controls = [ ["max_attempts", "work.autoRecovery.maxAttempts", auto?.limits?.min_attempts, auto?.limits?.max_attempts], ["max_active_seconds", "work.autoRecovery.maxActiveSeconds", auto?.limits?.min_active_seconds, auto?.limits?.max_active_seconds], ["expires_in_seconds", "work.autoRecovery.expiresSeconds", auto?.limits?.min_expires_seconds, auto?.limits?.max_expires_seconds] ] as const;
  return <section aria-label={t("work.autoRecovery")}>
    <h4>{t("work.autoRecovery")}</h4>
    <p>{t("work.autoRecovery.warning")}</p><p>{t("work.autoRecovery.budgetHint")}</p><p>{t("work.autoRecovery.approvalHint")}</p><p role="note">{t("work.autoRecovery.stopHint")}</p>
    {result && <AutoRecoveryReceipt result={result} t={t} />}
    {mandate ? <>
      <p>{t("work.autoRecovery.mandate")}: {mandate.mandate_id} · {mandate.version}{mandate.turn_id && ` · ${mandate.turn_id}`}</p>
      <p role="status">{autoRecoveryState(mandate.state, t)}</p>
      <p>{t("work.autoRecovery.attemptsUsed")}: {mandate.attempts_used} / {mandate.max_attempts}</p><p>{t("work.autoRecovery.spentSeconds")}: {mandate.spent_active_seconds} / {mandate.max_active_seconds}</p>
      <p>{t("work.autoRecovery.expiresAt")}: {mandate.expires_at}</p>{mandate.reason && <p>{mandate.reason}</p>}
    </> : <p>{t("work.autoRecovery.notAuthorized")}</p>}
    {auto?.complete !== true && <p role="note">{t("work.autoRecovery.incomplete")}</p>}
    {(!authorize || auto?.read_only_reason) && <p role="note">{recoveryReason(auto?.read_only_reason, t)}</p>}
    <h5>{t("work.autoRecovery.attempts")}</h5><ul>{auto?.attempts?.map(attempt => <li key={attempt.attempt_id}><p>{attempt.state}{attempt.reason && ` · ${attempt.reason}`}</p><p>{t("work.reference")}: attempt_id={attempt.attempt_id} · source_turn={attempt.source_turn}{attempt.turn_id && ` · turn_id=${attempt.turn_id}`}</p></li>)}</ul>
    <div className="remote-agent-actions"><button type="button" disabled={busy || !authorize} onClick={() => setConfirmation("authorize")}>{t("work.autoRecovery.authorize")}</button><button type="button" disabled={busy || !revoke} onClick={() => setConfirmation("revoke")}>{t("work.autoRecovery.revoke")}</button></div>
    {confirmation && <fieldset disabled={busy}><legend>{t(confirmation === "authorize" ? "work.autoRecovery.authorize" : "work.autoRecovery.revoke")}</legend>
      <p>{t(confirmation === "authorize" ? "work.autoRecovery.warning" : "work.autoRecovery.stopHint")}</p>
      {confirmation === "authorize" ? <>{controls.map(([key, label, min, max]) => <p key={key}><label>{t(label)}<br /><input type="number" aria-label={t(label)} min={min} max={max} step={1} value={budget[key]} aria-invalid={!validBudget || undefined} onChange={event => setBudget(old => ({ ...old, [key]: event.target.value }))} /> <small>{min}–{max}</small></label></p>)}<p>{t("work.autoRecovery.budgetHint")}</p><p>{t("work.autoRecovery.approvalHint")}</p></> : mandate && <p>{t("work.autoRecovery.mandate")}: {mandate.mandate_id} · {mandate.version}</p>}
      <button type="button" disabled={busy || (confirmation === "authorize" ? !authorize || !validBudget : !revoke)} onClick={() => mutate(confirmation === "authorize" ? "authorize_auto_recovery" : "revoke_auto_recovery", confirmation === "authorize" ? { max_attempts: Number(budget.max_attempts), max_active_seconds: Number(budget.max_active_seconds), expires_in_seconds: Number(budget.expires_in_seconds) } : { mandate_id: mandate!.mandate_id, mandate_version: mandate!.version })}>{t("Confirm")}</button>
      <button type="button" disabled={busy} onClick={() => setConfirmation(undefined)}>{t("Cancel")}</button>
    </fieldset>}
  </section>;
}
function WorkDetailsView({ details, busy, readOnly, manualSupported, autoSupported, autoResult, autoRecover, t, reason, setReason, answers, setAnswers, confirmation, setConfirmation, result, back, refresh, recover, review, openCall }: {
  details: WorkDetails; busy: boolean; readOnly: boolean; manualSupported: boolean; autoSupported: boolean; autoResult?: AutoRecoveryMutation; autoRecover(operation: AutoRecoveryOperation, fields: Record<string, unknown>): void; t: Translator; reason: string; setReason(value: string): void;
  answers: Record<string, { text: string; option: string }>; setAnswers(value: Record<string, { text: string; option: string }>): void;
  confirmation?: RecoveryOperation; setConfirmation(value: RecoveryOperation | undefined): void; result?: WorkMutation;
  back(): void; refresh(): void; recover(operation: RecoveryOperation | "check" | "save_answer", fields?: Record<string, unknown>): void;
  review(id: string): void; openCall(action: WorkAction): (() => void) | undefined;
}) {
  const eligible = recoveryEligible(details, readOnly, manualSupported);
  const disabledReason = readOnly ? t("work.reason.read_only") : details.complete !== true ? t("work.reason.facts_incomplete") : !validLifecycle(details.lifecycle) ? t("work.reason.execution_unverified") : recoveryReason(details.read_only_reason, t);
  const allowed = (operation: RecoveryOperation | "check" | "save_answer") => recoveryAllowed(details, operation, readOnly, manualSupported);
  const validReason = !!reason.trim() && byteLength(reason) <= 512;
  return <section aria-label={t("work.details")} className="remote-agent-task">
    <div className="remote-agent-heading"><button type="button" disabled={busy} onClick={back}>{t("Back")}</button><h3>{t("work.details")}</h3><button type="button" disabled={busy} onClick={refresh}>{t("Refresh")}</button></div>
    <p>{t("work.detailsReadOnly")}</p>
    <WorkSummary work={details.overview} busy={busy} t={t} review={review} openCall={openCall} />
    <p role="status">{t("work.lifecycle")}: {lifecycleLabel(details.lifecycle, t)} · {details.lifecycle?.version}{details.lifecycle?.turn_id && ` · ${details.lifecycle.turn_id}`}</p>
    <p>{t("work.recoveryVersion")}: {details.recovery_version}</p>
    <p>{t("work.lifecycleHint")}</p>
    {(!eligible || details.read_only_reason || !allowed("continue") || !allowed("pause") || !allowed("end") || !allowed("check") || details.can_save_answer !== true) && <p role="note">{disabledReason}</p>}
    {result && <p role="status">{t("work.response")}: {["active", "saved", "checking", "partial", "checked", "reserved", "admitted", "running", "interrupted", "paused", "ended"].includes(result.state) ? t(`work.response.${result.state}` as MessageKey) : `${t("work.stage.unknown")} · ${result.state}`}{result.recovery_id && ` · ${result.recovery_id}`}{result.turn_id && ` · ${result.turn_id}`}</p>}
    {autoSupported && <WorkAutoRecoveryView key={`${details.overview.work_id}:${details.auto_recovery?.mandate?.mandate_id ?? ""}:${details.auto_recovery?.mandate?.version ?? ""}:${autoResult ? "receipt" : ""}`} details={details} busy={busy} readOnly={readOnly} t={t} result={autoResult} mutate={autoRecover} />}
    <h4>{t("work.contract")}</h4>
    <p className="remote-call-input">{t("Goal")}: {details.spec.goal}</p><p className="remote-call-input">{t("work.scope")}: {details.spec.scope}</p>
    <p className="remote-call-input">{t("Acceptance criteria")}: {details.spec.acceptance}</p>
    {details.spec.constraints && <p className="remote-call-input">{t("work.constraints")}: {details.spec.constraints}</p>}
    <h5>{t("work.requiredChecks")}</h5>
    <ul>{details.spec.required_checks?.map(check => <li key={check.check_id}><p>{check.description} · {check.check_id}</p><p>{check.sources.map(source => t(evidenceLabel(source))).join(" · ")}</p>{check.review_paths?.map(path => <p key={path}>{path}</p>)}{check.test && <p className="remote-call-input">{t("Isolated JavaScript tests")} · {JSON.stringify(check.test)}</p>}{check.command && <p className="remote-call-input">{t("Isolated project command")} · {JSON.stringify(check.command)}</p>}</li>)}</ul>
    <h4>{t("work.remaining")}</h4>
    <ul>{details.remaining?.map(item => <li key={item.item_id}><p>{item.deliverable}</p><p>{t("work.reference")}: item_id={item.item_id} · item_revision={item.item_revision} · server={item.server} · project_id={item.project_id} · agent={item.agent}{item.workspace_id && ` · workspace_id=${item.workspace_id}`}</p></li>)}</ul>
    <h4>{t("work.retained")}</h4><p>{t("work.retainedHint")}</p>
    <ul>{details.retained?.map((item, index) => <li key={index}><p>{conclusionLabel(item.state, t)} · {t(evidenceLabel(item.verification))}</p><p>{t("work.reference")}: item_id={item.item_id} · submission_id={item.submission_id} · candidate_id={item.candidate_id}</p>{item.submission_id && <button type="button" disabled={busy} onClick={() => review(item.submission_id)}>{t("work.reviewAction")}</button>}</li>)}</ul>
    <h4>{t("work.blockers")}</h4><p>{t("work.checkHint")}</p>
    <ul>{details.blockers?.map((blocker, index) => {
      const navigate = openCall(blocker);
      return <li key={index}><p>{actionLabel(blocker.kind, t)}{blocker.owner && ` · ${t("work.owner")}: ${ownerLabel(blocker.owner, t)}`}</p><p>{t("work.reference")}: {Object.entries(blocker).filter(([key]) => key !== "kind" && key !== "owner").map(([key, value]) => `${key}=${value}`).join(" · ")}</p>{navigate && <button type="button" disabled={busy} onClick={navigate}>{t("work.openCall")}</button>}</li>;
    })}</ul>
    <button type="button" disabled={busy || !allowed("check")} title={!allowed("check") ? disabledReason : undefined} onClick={() => recover("check")}>{t("work.check")}</button>
    <h4>{t("work.questions")}</h4><p>{t("work.saveAnswerHint")}</p>
    {details.questions?.map(question => {
      const draft = answers[question.attention_id] ?? { text: "", option: "" };
      const options = question.options ?? [];
      const valid = options.length ? Number(draft.option) >= 1 && Number(draft.option) <= options.length && !draft.text : !!draft.text.trim() && byteLength(draft.text) <= 1024 && !draft.option;
      const save = allowed("save_answer");
      const navigate = openCall({ kind: "awaiting_answer", ...question });
      return <fieldset key={question.attention_id} disabled={busy}>
        <legend>{question.question}</legend><p>{t("work.questionState")}: {question.state}</p>
        <p>{t("work.reference")}: attention_id={question.attention_id} · item_id={question.item_id} · item_revision={question.item_revision}{question.server && ` · server=${question.server}`}{question.task_id && ` · task_id=${question.task_id}`}{question.turn_id && ` · turn_id=${question.turn_id}`}</p>
        {question.saved_answer && <p>{t("work.savedAnswer", { revision: question.saved_answer.revision })}: {question.saved_answer.text}{question.saved_answer.option != null && ` · ${question.saved_answer.option}`}</p>}
        {options.length ? <label>{t("Your answer")}<select disabled={busy || !save} value={draft.option} onChange={event => setAnswers({ ...answers, [question.attention_id]: { text: "", option: event.target.value } })}><option value="">—</option>{options.map((option, index) => <option key={index} value={index + 1}>{option}</option>)}</select></label> : <BasisInput title="Your answer" budget={1024} value={draft.text} disabled={busy || !save} t={t} onChange={text => setAnswers({ ...answers, [question.attention_id]: { text, option: "" } })} />}
        <button type="button" disabled={busy || !save || !valid} title={!save ? disabledReason : undefined} onClick={() => recover("save_answer", { attention_id: question.attention_id, ...(options.length ? { answer_option: Number(draft.option) } : { answer_text: draft.text }) })}>{t("work.saveAnswer")}</button>
        {navigate && <button type="button" disabled={busy} onClick={navigate}>{t("work.openCall")}</button>}
      </fieldset>;
    })}
    <p role="note">{t("work.continueWarning")}</p><p>{t("work.manualStateHint")}</p>
    <BasisInput title="work.reason" budget={512} value={reason} disabled={busy || !eligible} t={t} onChange={setReason} />
    <div className="remote-agent-actions">{(["continue", "pause", "end"] as const).map(operation => <button type="button" key={operation} disabled={busy || !allowed(operation) || operation !== "continue" && !validReason} title={!allowed(operation) ? disabledReason : undefined} onClick={() => setConfirmation(operation)}>{t(`work.${operation}`)}</button>)}</div>
    {confirmation && <fieldset disabled={busy}><legend>{t(`work.${confirmation}`)}</legend><p>{t(confirmation === "continue" ? "work.continueWarning" : "work.manualStateHint")}</p>{confirmation !== "continue" && <p>{reason}</p>}<button type="button" disabled={busy || !allowed(confirmation) || confirmation !== "continue" && !validReason} onClick={() => recover(confirmation, confirmation === "continue" ? {} : { reason })}>{t("Confirm")}</button><button type="button" disabled={busy} onClick={() => setConfirmation(undefined)}>{t("Cancel")}</button></fieldset>}
  </section>;
}

export function WorkAcceptanceControl({ remote, t, readOnly = false, ...navigation }: { remote: RemoteAgents; t: Translator; readOnly?: boolean } & Partial<CallNavigation>) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <div className="remote-calls-control">
    <button type="button" ref={trigger} aria-haspopup="dialog" onClick={() => setOpen(true)}><ClipboardList size={14} aria-hidden="true" />{t("Work acceptance")}</button>
    {open && <WorkAcceptanceDialog key={remote.contextKey} remote={remote} t={t} readOnly={readOnly} navigation={navigation} close={() => { setOpen(false); requestAnimationFrame(() => trigger.current?.focus()); }} />}
  </div>;
}

function WorkAcceptanceDialog({ remote, t, readOnly, navigation, close }: { remote: RemoteAgents; t: Translator; readOnly: boolean; navigation: Partial<CallNavigation>; close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const alive = useRef(false);
  const [items, setItems] = useState<Submission[]>();
  const [next, setNext] = useState(0);
  const [canViewOverview, setCanViewOverview] = useState(false);
  const [works, setWorks] = useState<WorkOverview[]>();
  const [overviewNext, setOverviewNext] = useState(0);
  const [call, setCall] = useState<RemoteCall>();
  const [canRecover, setCanRecover] = useState(false);
  const [canAutoRecover, setCanAutoRecover] = useState(false);
  const [autoRecoveryStatus, setAutoRecoveryStatus] = useState<AutoRecoveryMutation>();
  const autoRetry = useRef<{ key: string; id: string } | undefined>(undefined);
  const [details, setDetails] = useState<WorkDetails>();
  const [confirmation, setConfirmation] = useState<RecoveryOperation>();
  const [answers, setAnswers] = useState<Record<string, { text: string; option: string }>>({});
  const [recoveryStatus, setRecoveryStatus] = useState<WorkMutation>();
  const [value, setValue] = useState<Review>();
  const [canViewGrants, setCanViewGrants] = useState(false);
  const [grants, setGrants] = useState<Authorizations>();
  const [drafts, setDrafts] = useState<Record<string, { status: string; basis: string }>>({});
  const [reason, setReason] = useState("");
  const [risk, setRisk] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const retry = useRef<{ key: string; id: string } | undefined>(undefined);
  const pendingCheck = useRef<{ workID: string; request: Record<string, unknown> } | undefined>(undefined);
  async function run(action: () => Promise<void>) {
    setBusy(true); setError("");
    try { await action(); } catch (error) { if (alive.current) setError(error instanceof Error ? error.message : String(error)); }
    finally { if (alive.current) setBusy(false); }
  }
  async function overview(after = 0) {
    if (!after && alive.current) { setWorks(undefined); setOverviewNext(0); }
    const page = await remote.work<Page<WorkOverview>>({ operation: "overview", ...(after ? { after } : {}) });
    if (alive.current) {
      setWorks(old => mergeBy(after ? old ?? [] : [], page.items, work => work.work_id));
      setOverviewNext(page.next ?? 0);
    }
  }
  async function list(after = 0) {
    const page = await remote.work<Page<Submission> & { work_delegations?: boolean; work_overview?: boolean; work_recovery?: boolean; work_auto_recovery?: boolean }>({ operation: "list", ...(after ? { after } : {}) });
    if (!alive.current) return;
    if (!after) {
      setCanViewGrants(page.work_delegations === true);
      setCanViewOverview(page.work_overview === true);
      setCanRecover(page.work_recovery === true);
      setCanAutoRecover(page.work_auto_recovery === true);
      setWorks(undefined); setOverviewNext(0);
    }
    setItems(old => mergeBy(after ? old ?? [] : [], page.items, item => item.submission_id)); setNext(page.next ?? 0);
    if (!after && page.work_overview === true) await overview();
  }
  function authorizations(fields: Record<string, unknown> = { operation: "delegations" }) {
    if (readOnly && fields.operation !== "delegations") return;
    void run(async () => {
      const page = await remote.work<Authorizations>(fields);
      if (alive.current) setGrants(page);
    });
  }
  function openCall(action: WorkAction) {
    if (!navigation.onContext || !navigation.onOpenChat || !navigation.onError || !action.server || !action.task_id || !action.turn_id) return;
    const entry = remote.calls.find(entry => entry.server === action.server && entry.task.task_id === action.task_id && entry.task.turn_id === action.turn_id);
    return entry ? () => setCall(entry) : undefined;
  }
  async function readDetails(work: Pick<WorkOverview, "work_id" | "spec_revision">) {
    if (!canRecover && !canAutoRecover) return;
    const data = await remote.work<WorkDetails>({ operation: "details", work_id: work.work_id, spec_revision: work.spec_revision });
    if (alive.current) { setDetails(data); setConfirmation(undefined); setAnswers({}); setReason(""); setRecoveryStatus(undefined); setAutoRecoveryStatus(undefined); }
  }
  async function refreshDetails(workID: string) {
    if (!canRecover && !canAutoRecover) return;
    let after = 0;
    for (;;) {
      const page = await remote.work<Page<WorkOverview>>({ operation: "overview", ...(after ? { after } : {}) });
      if (!alive.current) return;
      const current = page.items.find(work => work.work_id === workID);
      if (current) { await readDetails(current); return; }
      if (!page.next || page.next <= after) throw new Error(t("work.unavailable"));
      after = page.next;
    }
  }
  async function autoRecover(operation: AutoRecoveryOperation, fields: Record<string, unknown>) {
    if (!details || !canAutoRecover) return;
    if (operation === "authorize_auto_recovery" && (!canAuthorizeAutoRecovery(details, readOnly) || !validAutoRecoveryBudget({ max_attempts: String(fields.max_attempts), max_active_seconds: String(fields.max_active_seconds), expires_in_seconds: String(fields.expires_in_seconds) }, details.auto_recovery?.limits))) return;
    if (operation === "revoke_auto_recovery" && (!canRevokeAutoRecovery(details.auto_recovery) || fields.mandate_id !== details.auto_recovery?.mandate?.mandate_id || fields.mandate_version !== details.auto_recovery?.mandate?.version)) return;
    const request = { operation, work_id: details.overview.work_id, ...(operation === "authorize_auto_recovery" ? { spec_revision: details.overview.spec_revision, recovery_version: details.recovery_version } : {}), ...fields };
    const key = JSON.stringify(request);
    if (autoRetry.current?.key !== key) autoRetry.current = { key, id: newRequestID() };
    const result = await remote.work<AutoRecoveryMutation>({ ...request, request_id: autoRetry.current.id });
    autoRetry.current = undefined;
    if (alive.current) {
      setDetails(result.details); setAutoRecoveryStatus(result); setRecoveryStatus(undefined); setConfirmation(undefined); setAnswers({}); setReason("");
      if (!result.details) { setWorks(undefined); setItems(undefined); setValue(undefined); setGrants(undefined); }
    }
  }
  // 重试保留同一请求；刷新只读取服务器事实，不自动恢复或重发操作。
  async function recover(operation: RecoveryOperation | "save_answer" | "check", fields: Record<string, unknown> = {}) {
    if (!details || !recoveryAllowed(details, operation, readOnly, canRecover)) return;
    const request = { operation, work_id: details.overview.work_id, spec_revision: details.overview.spec_revision, recovery_version: details.recovery_version, ...fields };
    const key = JSON.stringify(request);
    if (retry.current?.key !== key) retry.current = { key, id: newRequestID() };
    const input = operation === "check" && pendingCheck.current?.workID === details.overview.work_id ? pendingCheck.current.request : { ...request, request_id: retry.current.id };
    if (operation === "check") pendingCheck.current = { workID: details.overview.work_id, request: input };
    let result: WorkMutation;
    try {
      result = await remote.work<WorkMutation>(input);
    } catch (error) {
      if (operation === "check" && error instanceof APIError && error.code === "stale_work_check") {
        pendingCheck.current = undefined;
        retry.current = undefined;
      }
      throw error;
    }
    if (operation === "check" && result.state === "checked") pendingCheck.current = undefined;
    retry.current = undefined;
    if (alive.current) { setDetails(result.details); setRecoveryStatus(result); setConfirmation(undefined); setAnswers({}); setReason(""); }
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
    if (!value || readOnly) return;
    const request = { submission_id: value.submission.submission_id, review_version: value.review.review_version, ...fields };
    const key = JSON.stringify(request);
    if (retry.current?.key !== key) retry.current = { key, id: newRequestID() };
    await remote.work({ ...request, request_id: retry.current.id });
    retry.current = undefined;
    if (alive.current) { setDrafts({}); await review(value.submission.submission_id); }
  }
  async function history(kind: "confirmations" | "decisions" | "host_checks" | "check_reads" | "independent_reviews" | "reworks") {
    if (!value) return;
    const page = await remote.work<Page<Confirmation | Decision | HostCheck | CheckRead | IndependentReview | Rework>>({ operation: kind, submission_id: value.submission.submission_id, after: value[kind]?.next });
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
      {autoRecoveryStatus && !autoRecoveryStatus.details ? <article className="remote-agent-task"><AutoRecoveryReceipt result={autoRecoveryStatus} t={t} /><p>{t("work.autoRecovery.detailsUnavailable")}</p><p>{t("work.autoRecovery.stopHint")}</p></article> : grants ? <article className="remote-agent-task">
        <div className="remote-agent-heading">
          <button type="button" disabled={busy} onClick={() => { setGrants(undefined); setError(""); }}>{t("Back")}</button>
          <h3>{t("Work authorizations")}</h3>
          <button type="button" disabled={busy} onClick={() => authorizations()}>{t("Refresh")}</button>
        </div>
        <p>{t("Account setting for ordinary delegation")}: {t(grants.auto_delegate ? "On" : "Off")}</p>
        {grants.origin_turn && <>
          <p>{t("Parent turn")}: {grants.origin_turn}</p>
          <p>{t("These limits apply to all new local and remote delegations until the turn ends. They cannot be relaxed during this turn. Running tasks are not stopped.")}</p>
          {grants.mode && <p role="status">{t(grants.mode === "paused" ? "New delegations paused" : "Each delegation requires confirmation")}</p>}
          <div className="remote-agent-actions">
            {!grants.mode && <button type="button" disabled={busy || readOnly} onClick={() => authorizations({ operation: "limit_delegation", origin_turn: grants.origin_turn, decision: "confirm_each" })}>{t("Confirm each delegation")}</button>}
            {grants.mode !== "paused" && <button type="button" disabled={busy || readOnly} onClick={() => authorizations({ operation: "limit_delegation", origin_turn: grants.origin_turn, decision: "paused" })}>{t("Pause new delegations")}</button>}
          </div>
        </>}
        {!grants.items.length && <p>{t("No temporary work authorizations")}</p>}
        {grants.items.map(entry => <section key={entry.approval_id}>
          <h4>{entry.deliverable}</h4>
          <p role="status">{t(entry.revoked_at ? "Authorization revoked" : entry.active ? "Active" : "Expired")} · {t("Assignments authorized: {count}", { count: entry.uses })}</p>
          <p>{entry.server && entry.server !== "local" ? `${entry.server_name || entry.server} (${entry.server})` : t("Local")} · {entry.project_name} ({entry.project_id}) · {entry.workspace_id || t("Project directory")}</p>
          <p>{[entry.agent, entry.model || t("Default"), entry.reasoning_effort, entry.permission_mode].filter(Boolean).join(" · ")}</p>
          <p>{t("Parent turn")}: {entry.origin_turn}</p>
          <p>{entry.work_id} · {entry.spec_revision} / {entry.item_id} · {entry.item_revision}</p>
          <p>{t("Approved inputs")}: {[entry.input_digest, ...(entry.dependency_report_ids ?? [])].join(" · ")}</p>
          {entry.configuration_digest && <p>{t("Configuration digest")}: {entry.configuration_digest}</p>}
          {entry.server && entry.server !== "local" && <p>{t("Remote authorization applies only on the source host. Target permissions and configuration are rechecked before each delegation.")}</p>}
          {!entry.revoked_at && entry.origin_turn === grants.origin_turn && <button type="button" disabled={busy || readOnly} onClick={() => authorizations({ operation: "revoke_delegation", approval_id: entry.approval_id })}>{t("Revoke work authorization")}</button>}
        </section>)}
        {!!grants.next && <button type="button" disabled={busy} onClick={() => authorizations({ operation: "delegations", after: grants.next })}>{t("Load more")}</button>}
      </article> : details && !value ? <WorkDetailsView details={details} busy={busy} readOnly={readOnly} manualSupported={canRecover} autoSupported={canAutoRecover} autoResult={autoRecoveryStatus} autoRecover={(operation, fields) => void run(() => autoRecover(operation, fields))} t={t} reason={reason} setReason={setReason} answers={answers} setAnswers={setAnswers} confirmation={confirmation} setConfirmation={setConfirmation} result={recoveryStatus}
        back={() => { setDetails(undefined); setConfirmation(undefined); setAnswers({}); setReason(""); setRecoveryStatus(undefined); setAutoRecoveryStatus(undefined); void run(() => list()); }} refresh={() => void run(() => refreshDetails(details.overview.work_id))}
        recover={(operation, fields) => void run(() => recover(operation, fields))} review={id => void run(() => review(id))} openCall={openCall} /> : !value ? <div className="remote-calls-list">
        {canViewOverview && <section aria-label={t("work.overview")}>
          <div className="remote-agent-heading"><h3>{t("work.overview")}</h3><button type="button" disabled={busy} onClick={() => void run(() => overview())}>{t("Refresh")}</button></div>
          {!works && <p role="status">{t(busy ? "Loading…" : "work.unavailable")}</p>}
          {works?.length === 0 && <p>{t("work.noWorks")}</p>}
          {works?.map(work => <WorkSummary key={work.work_id} work={work} busy={busy} t={t} review={id => void run(() => review(id))} details={canRecover || canAutoRecover ? () => void run(() => readDetails(work)) : undefined} openCall={openCall} />)}
          {!!overviewNext && <button type="button" disabled={busy} onClick={() => void run(() => overview(overviewNext))}>{t("Load more")} · {t("work.overview")}</button>}
        </section>}
        {canViewOverview && <h3>{t("work.candidates")}</h3>}
        {canViewGrants && <button type="button" disabled={busy} onClick={() => authorizations()}>{t("Work authorizations")}</button>}
        {!items && (error ? <button type="button" disabled={busy} onClick={() => void run(() => list())}>{t("Retry")}</button> : <p role="status">{t("Loading…")}</p>)}
        {items?.length === 0 && !busy && <p>{t("No submitted candidates")}</p>}
        {items?.map(item => <button type="button" key={item.submission_id} disabled={busy} onClick={() => void run(() => review(item.submission_id))}>{item.item_id} · {item.item_revision} · {item.request.candidate_id}</button>)}
        {!!next && <button type="button" disabled={busy} onClick={() => void run(() => list(next))}>{t("Load more")}</button>}
      </div> : <article className="remote-agent-task">
        <button type="button" disabled={busy} onClick={() => { setValue(undefined); setDrafts({}); setReason(""); }}>{t("Back")}</button>
        <h3>{value.spec.goal}</h3><p>{value.spec.acceptance}</p>
        <CandidateIdentity candidate={value.candidate} t={t} />
        <p role="status">{t(value.review.current ? "Current submission" : "Expired submission")} · {t(evidenceLabel(value.review.verification))}</p>
        {value.acceptance_state && <p role="status">{t(({ pending_acceptance: "Pending acceptance", rework: "Rework required", accepted: "Candidate accepted", accepted_unverified: "Candidate accepted with unverified risk", expired_submission: "Expired submission" } as Record<string, MessageKey>)[value.acceptance_state] ?? "Pending acceptance")}</p>}
        {value.handed_back && <p>{t("The turn ended without completing acceptance. You can take over here; no execution was restarted.")}</p>}
        {value.review.reasons.length > 0 && <ul>{value.review.reasons.map(reason => <li key={reason}>{reason}</li>)}</ul>}
        <p>{t("Confirm checks against this exact candidate. Confirmation does not run tools.")}</p>
        {!checks.length && <p>{t("Required check contract is missing")}</p>}
        {checks.map(check => <fieldset key={check.check_id} disabled={busy || readOnly || !value.review.current}>
          <legend>{check.description} · {check.check_id}</legend><p>{check.status} {check.confirmed_by}</p>
          {check.verifier === "git_tree_integrity" && <p>{t("Git tree integrity (not tests)")}</p>}
          {check.test && <>
            <p>{t("Isolated JavaScript tests")} · {check.test.path}</p>
            {check.test.files?.map(path => <p key={path}>{path}</p>)}
            <p>{t("Input → expected output")}</p>
            {check.test.cases.map((example, i) => <p key={i} className="remote-call-input">{t("Case {number}", { number: i + 1 })}: {JSON.stringify(example.input)} → {JSON.stringify(example.expected)}</p>)}
          </>}
          {check.command && <><p>{t("Isolated project command")}</p><p>{t("Container image")}: {check.command.image}</p><p className="remote-call-input">{JSON.stringify(check.command.argv)}</p></>}
          {check.verifier === "independent_content_review" && <>
            <p>{t("Content review (not tests)")}</p>
            {check.review_paths?.map(path => <p key={path}>{path}</p>)}
          </>}
          {check.source && <p>{t(evidenceLabel(check.source))} · {check.evidence_id}</p>}
          <label>{t("Check result")}<select value={drafts[check.check_id]?.status ?? ""} onChange={event => setDrafts(old => ({ ...old, [check.check_id]: { basis: old[check.check_id]?.basis ?? "", status: event.target.value } }))}><option value="">—</option>{check.sources.includes("human_confirmed") && <option value="passed">{t("Passed")}</option>}<option value="failed">{t("Failed")}</option></select></label>
          <BasisInput title="Verification basis" budget={256} value={drafts[check.check_id]?.basis ?? ""} disabled={busy || readOnly || !value.review.current} t={t} onChange={basis => setDrafts(old => ({ ...old, [check.check_id]: { status: old[check.check_id]?.status ?? "", basis } }))} />
        </fieldset>)}
        {checks.length > 0 && <p>{t(partialCheckHint)}</p>}
        <button type="button" disabled={busy || readOnly || !value.review.current || !validChecks} onClick={() => void run(() => mutate({ operation: "confirm_checks", checks: started.map(check => ({ check_id: check.check_id, ...drafts[check.check_id] })) }))}>{t("Record check confirmation")}</button>
        <BasisInput title="Decision basis" budget={512} value={reason} disabled={busy || readOnly} t={t} onChange={setReason} />
        {!value.review.ordinary_eligible && <label><input type="checkbox" checked={risk} disabled={busy || readOnly} onChange={event => setRisk(event.target.checked)} />{t("I accept the unverified candidate risk. Required checks and known failures cannot be skipped.")}</label>}
        <div className="remote-agent-actions">
          <button type="button" disabled={busy || readOnly || !value.review.current || !validReason} onClick={() => void run(() => mutate({ operation: "decide", decision: "reject", reason }))}>{t("Request rework")}</button>
          <button type="button" disabled={busy || readOnly || !validReason || !value.review.human_eligible || !value.review.ordinary_eligible && !risk} onClick={() => void run(() => mutate({ operation: "decide", decision: value.review.ordinary_eligible ? "accept" : "accept_unverified", reason, ...(!value.review.ordinary_eligible ? { accept_unverified_risk: true } : {}) }))}>{t("Accept candidate")}</button>
          <button type="button" disabled={busy} onClick={() => void run(() => review(value.submission.submission_id))}>{t("Refresh")}</button>
        </div>
        {!!value.check_reads?.items.length && <><h4>{t("Native check read receipts")}</h4><p>{t("Native output reads do not verify this candidate or satisfy required checks.")}</p></>}
        {value.check_reads?.items.map(read => <section key={read.check_read_id}>
          <p>{read.tool_id} · {read.reported_status} · {read.source} · {t("Unverified")} · {read.check_read_id}</p>
          <p>{t("Observed by {name}", { name: read.read_by })} · {read.read_agent} · {read.read_turn}</p>
          <p>{t("Server")}: {read.execution.server} · {read.execution.task_id} · {read.execution.turn_id}</p>
          <p>{[read.source_agent, read.source_chat, read.source_session, read.source_turn].filter(Boolean).join(" · ")}</p>
          {read.remote && <><p>{t("Work share")}: {read.remote.share_id} · {read.remote.share_revision}</p><p>{t("Snapshot digest")}: {read.remote.snapshot_digest}</p></>}
          {read.reported_exit_code != null && <p>{t("Exit code")}: {read.reported_exit_code}</p>}
          <p>{t("Digest")}: {read.fingerprint}</p>
        </section>)}
        {!!value.check_reads?.next && <button type="button" disabled={busy} onClick={() => void run(() => history("check_reads"))}>{t("Load more")} · {t("Native check read receipts")}</button>}
        {!!value.host_checks?.items.length && <h4>{t("Host check evidence")}</h4>}
        {value.host_checks?.items.map(check => <div key={check.host_check_id}>
          <p>{check.request.check_id} · {check.status} · {t(evidenceLabel(check.source))}{!check.test && !check.command && ` · ${check.checked_by}`}</p>
          {check.command ? <>
            <p>{t("Isolated project command")} · {check.state} · {check.host_check_id}</p>
            <p>{t("Run approved by {name}", { name: check.checked_by })} · {check.command.approval_id}</p>
            <p>{t("Container image")}: {check.command.spec.image}</p><p className="remote-call-input">{JSON.stringify(check.command.spec.argv)}</p>
            <p>{t("Read-only candidate")} · {t("File count")}: {check.command.file_count} · {check.command.bytes}</p>
            <p>{t("Digest")}: {check.command.snapshot_digest}</p><p>{check.environment} · {check.command.runtime_digest}</p>
            {check.command.exit_code != null && <p>{t("Exit code")}: {check.command.exit_code}</p>}
            <p>{t("Output digest")}: {check.command.output_digest} · {check.command.output_bytes}</p>
            <p>{t("Check stop confirmed")}: {t(check.command.cleanup_confirmed ? "On" : "Off")}</p>
          </> : check.test ? <>
            <p>{t("Isolated JavaScript tests")} · {check.state} · {check.host_check_id}</p>
            <p>{t("Run approved by {name}", { name: check.checked_by })} · {check.test.approval_id}</p>
            <p>{check.environment} · {check.test.engine_digest}</p>
            {check.test.artifacts.map(file => <p key={file.path}>{file.path} · {t("Host artifact identity")} · {file.content_digest}</p>)}
            {check.test.cases.map(result => <p key={result.index}>{t("Case {number}", { number: result.index })} · {result.exit_status} · {result.status}{result.output_digest && ` · ${result.output_digest}`}</p>)}
            {check.result_ref && <p>{t("Digest")}: {check.result_ref}</p>}
          </> : <p>{check.verifier === "git_tree_integrity" ? t("Git tree integrity (not tests)") : check.verifier} · {check.result_ref}</p>}
          <SourceInputVerification proof={check.remote_inputs} t={t} />
          {check.reason && <p>{check.reason}</p>}
        </div>)}
        {!!value.host_checks?.next && <button type="button" disabled={busy} onClick={() => void run(() => history("host_checks"))}>{t("Load more")} · {t("Host check evidence")}</button>}
        {!!value.independent_reviews?.items.length && <h4>{t("Independent review evidence")}</h4>}
        {value.independent_reviews?.items.map(receipt => <div key={receipt.review_id}>
          <p>{receipt.request.check_id} · {receipt.state} · {receipt.status} · {t(evidenceLabel(receipt.source))} · {receipt.review_id}</p>
          <p>{[receipt.reviewer, receipt.model, receipt.receiver, receipt.native_session, receipt.native_turn].filter(Boolean).join(" · ")}</p>
          {receipt.basis && <p>{receipt.basis}</p>}
          {receipt.reason && <p>{receipt.reason}</p>}
          <SourceInputVerification proof={receipt.remote_inputs} t={t} />
          <p>{t("Review input digest")}: {receipt.input_digest}</p>
          {receipt.result_digest && <p>{t("Review result digest")}: {receipt.result_digest}</p>}
          {receipt.artifacts.map(file => <p key={file.path}>{file.path} · {file.source === "host_artifact_identity" ? t("Host artifact identity") : file.source} · {file.content_digest}</p>)}
        </div>)}
        {!!value.independent_reviews?.next && <button type="button" disabled={busy} onClick={() => void run(() => history("independent_reviews"))}>{t("Load more")} · {t("Independent review evidence")}</button>}
        {!!value.reworks?.items.length && <h4>{t("Rework handoffs")}</h4>}
        {value.reworks?.items.map(entry => <section key={entry.rework_id}>
          <p role="status">{t(entry.resolved ? "Rework accepted" : "Rework remains unresolved")} · {entry.rework_id}</p>
          {entry.resolved && entry.state === "accepted_unverified" && <p>{t("Candidate accepted with unverified risk")}</p>}
          <p>{t("Rejected candidate")}: {entry.cause.candidate_id} · {entry.cause.acceptance_id}</p>
          {entry.cause.execution && <p>{t("Rejected execution")}: {entry.cause.execution.server} · {entry.cause.execution.task_id} · {entry.cause.execution.turn_id}</p>}
          <p>{entry.cause.reason}</p><p>{entry.cause.source} · {entry.cause.decided_by}</p>
          {entry.cause.head && <p>HEAD: {entry.cause.head}</p>}
          {entry.cause.tree && <p>{t("Git tree")}: {entry.cause.tree}</p>}
          {entry.cause.digest && <p>{t("Digest")}: {entry.cause.digest}</p>}
          {entry.cause.required_checks.map(check => <p key={check.check_id}>{check.check_id} · {check.status} · {check.source} · {check.evidence_id}</p>)}
          <p>{t("Replacement execution")}: {entry.target.task_id} · {entry.target.turn_id}</p>
          {entry.target.server && <p>{t("Replacement execution")} · {t("Server")}: {entry.target.server}</p>}
          <p>{t("Explicit replacement recorded")}: {t(entry.replacement_recorded ? "On" : "Off")}</p>
        </section>)}
        {!!value.reworks?.next && <button type="button" disabled={busy} onClick={() => void run(() => history("reworks"))}>{t("Load more")} · {t("Rework handoffs")}</button>}
        {value.confirmations?.items.map(confirmation => <div key={confirmation.confirmation_id}><p>{confirmation.source} · {confirmation.confirmed_by}</p>{confirmation.request.checks.map(check => <p key={check.check_id}>{check.check_id} · {check.status}: {check.basis}</p>)}</div>)}
        {!!value.confirmations?.next && <button type="button" disabled={busy} onClick={() => void run(() => history("confirmations"))}>{t("Load more")} · {t("Verification basis")}</button>}
        {value.decisions.items.map(decision => <p key={decision.acceptance_id}>{decision.request.decision} · {decision.source} · {decision.decided_by} · {t(decision.current ? "Current submission" : "Expired submission")}: {decision.request.reason}</p>)}
        {!!value.decisions.next && <button type="button" disabled={busy} onClick={() => void run(() => history("decisions"))}>{t("Load more")} · {t("Decision basis")}</button>}
      </article>}
    </div>
    {call && navigation.onError && navigation.onContext && navigation.onOpenChat && <RemoteCallsDialog remote={remote} t={t} readOnly={readOnly} groups={groupRemoteCalls(remote.calls)} initialCall={call} onError={navigation.onError} onContext={navigation.onContext} onOpenChat={navigation.onOpenChat} onClose={composer => { setCall(undefined); if (composer) close(); }} />}
  </dialog>, document.body);
}
