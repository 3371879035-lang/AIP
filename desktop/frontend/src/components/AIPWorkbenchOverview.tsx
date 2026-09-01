import type { ReactNode } from "react";
import { formatMoneyLocalized } from "../lib/money";
import type { AIPWorkbenchEvidence, AIPWorkbenchView } from "../lib/types";
import type { Locale } from "../lib/i18n";
import { aipCopy, type AIPCopyKey } from "./AIPCopy";

type WorkbenchTone = "working" | "verified" | "completed" | "waiting" | "stopped";
type WorkbenchText = (key: AIPCopyKey, values?: Record<string, string | number>) => string;

function workbenchState(view: AIPWorkbenchView, t: WorkbenchText): { label: string; tone: WorkbenchTone } {
  const { runState, deliveryState, verificationState } = view.status;
  if (runState === "blocked" || view.status.needsInput) {
    return { label: t("workbenchStateWaiting"), tone: "waiting" };
  }
  if (runState === "failed" || runState === "cancelled") {
    return { label: t("workbenchStateStopped"), tone: "stopped" };
  }
  if (runState === "completed" && deliveryState === "delivered" && verificationState === "verified") {
    return { label: t("workbenchStateVerified"), tone: "verified" };
  }
  if (runState === "completed") {
    return { label: t("workbenchStateCompleted"), tone: "completed" };
  }
  return { label: t("workbenchStateWorking"), tone: "working" };
}

function confirmationLabel(view: AIPWorkbenchView, t: WorkbenchText): string {
  if (!view.understanding.available) return t("workbenchNotGenerated");
  if (view.understanding.confirmationRequired) {
    const status = (view.understanding.confirmationStatus || "").trim().toLowerCase();
    if (status === "confirmed" || status === "accepted") return t("workbenchConfirmed");
    return t("workbenchWaitingConfirmation");
  }
  return t("workbenchNoConfirmationNeeded");
}

function evidenceLabel(evidence: AIPWorkbenchEvidence, t: WorkbenchText): string {
  switch (evidence.category) {
    case "harness":
      return t("workbenchEvidenceRuntime");
    case "checker":
      return t("workbenchEvidenceCheck");
    case "command":
      return t("workbenchEvidenceCommand");
    case "change":
      return t("workbenchEvidenceChange");
    default:
      return t("workbenchEvidenceRecord");
  }
}

function EvidenceList({ evidence, t }: { evidence: AIPWorkbenchEvidence[]; t: WorkbenchText }) {
  if (evidence.length === 0) return <p className="aip-workbench__empty">{t("workbenchNotGenerated")}</p>;
  return (
    <div className="aip-workbench__evidence-list">
      {evidence.map((item) => {
        const state = item.status === "passed" ? "passed" : item.status === "failed" ? "failed" : "recorded";
        const commandMeta = item.category === "command"
          ? [
              typeof item.exitCode === "number" ? `exit ${item.exitCode}` : "",
              item.timedOut ? "timeout" : "",
            ].filter(Boolean).join(" · ")
          : "";
        return (
          <article className={`aip-workbench__evidence aip-workbench__evidence--${state}`} key={`${item.id}:${item.summary || ""}`}>
            <div className="aip-workbench__evidence-head">
              <span>{evidenceLabel(item, t)}</span>
              <code>{item.id}</code>
            </div>
            {(item.summary || commandMeta) && <p>{[item.summary, commandMeta].filter(Boolean).join(" · ")}</p>}
            {item.output && (
              <details className="aip-workbench__output">
                <summary>{t("workbenchCommandOutput")}</summary>
                <pre>{item.output}</pre>
              </details>
            )}
          </article>
        );
      })}
    </div>
  );
}

function ClaimList({ title, values, tone }: { title: string; values: string[]; tone: "completed" | "partial" | "failed" | "unknown" }) {
  if (values.length === 0) return null;
  return (
    <div className={`aip-workbench__claims aip-workbench__claims--${tone}`}>
      <strong>{title}</strong>
      <ul>{values.map((value, index) => <li key={`${tone}:${index}:${value}`}>{value}</li>)}</ul>
    </div>
  );
}

function WorkbenchSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="aip-workbench__section">
      <h4>{title}</h4>
      {children}
    </section>
  );
}

export function AIPWorkbenchOverview({ view, locale, onResume }: { view: AIPWorkbenchView | null; locale: Locale; onResume?: () => void }) {
  if (!view?.available) return null;

  const t: WorkbenchText = (key, values) => aipCopy(locale, key, values);
  const state = workbenchState(view, t);
  const taskGoal = view.task.goal || view.understanding.goal || t("workbenchNotGenerated");
  const cost = view.status.costKnown
    ? formatMoneyLocalized(view.status.cost?.amount, view.status.cost?.currency, { locale, empty: "dash" })
    : "-";
  const calls = view.status.maxCalls && view.status.maxCalls > 0
    ? `${view.status.modelCalls ?? 0}/${view.status.maxCalls}`
    : view.status.modelCalls ? String(view.status.modelCalls) : "-";
  const attempt = view.status.attempt && view.status.attempt > 0 ? String(view.status.attempt) : "-";

  return (
    <section className="aip-workbench" data-testid="aip-workbench-overview" aria-label={t("workbenchTitle")}>
      <header className="aip-workbench__header">
        <div>
          <h3>{t("workbenchTitle")}</h3>
          <p>{taskGoal}</p>
        </div>
        <span className={`aip-workbench__state aip-workbench__state--${state.tone}`}>{state.label}</span>
      </header>

      <dl className="aip-workbench__runtime" aria-label={t("workbenchStatus")}>
        <div><dt>{t("workbenchAttempt")}</dt><dd>{attempt}</dd></div>
        <div><dt>{t("workbenchCost")}</dt><dd>{cost}</dd></div>
        <div><dt>{t("workbenchCalls")}</dt><dd>{calls}</dd></div>
      </dl>

      {view.status.resumeRequired && (
        <div className="aip-workbench__resume">
          <p>{t("workbenchResumeHint")}</p>
          <button type="button" onClick={onResume}>{t("workbenchResume")}</button>
        </div>
      )}

      <WorkbenchSection title={t("workbenchModelUnderstanding")}>
        <p className="aip-workbench__confirmation">{confirmationLabel(view, t)}</p>
        {view.understanding.interpretation && <p>{view.understanding.interpretation}</p>}
        {view.understanding.questions.length > 0 && <ul>{view.understanding.questions.map((question, index) => <li key={`${index}:${question}`}>{question}</li>)}</ul>}
      </WorkbenchSection>

      <WorkbenchSection title={t("workbenchCurrentTask")}>
        <p><strong>{t("workbenchGoal")}</strong>{taskGoal}</p>
        {view.task.outcomes.length > 0 && <ListBlock title={t("workbenchOutcomes")} values={view.task.outcomes} />}
        {view.task.nonGoals.length > 0 && <ListBlock title={t("workbenchNonGoals")} values={view.task.nonGoals} />}
      </WorkbenchSection>

      <WorkbenchSection title={t("workbenchBoundary")}>
        {view.boundary.available ? (
          <>
            <p>{t("workbenchScopeSummary", { read: view.boundary.readRoots ?? 0, write: view.boundary.writeRoots ?? 0, create: view.boundary.createRoots ?? 0 })}</p>
            {view.boundary.permissions.length > 0 && <ListBlock values={view.boundary.permissions} />}
            {view.boundary.riskBounds.length > 0 && <ListBlock title={t("workbenchRisks")} values={view.boundary.riskBounds} />}
          </>
        ) : <p className="aip-workbench__empty">{t("workbenchNotGenerated")}</p>}
      </WorkbenchSection>

      <WorkbenchSection title={t("workbenchAcceptance")}>
        {view.acceptance.length > 0 ? (
          <ul className="aip-workbench__acceptance">
            {view.acceptance.map((item) => <li key={item.id || item.description}><code>{item.id}</code><span>{item.description}</span>{item.expected && <em>{item.expected}</em>}</li>)}
          </ul>
        ) : <p className="aip-workbench__empty">{t("workbenchNotGenerated")}</p>}
      </WorkbenchSection>

      {view.plan && (
        <WorkbenchSection title={t("workbenchPlan")}>
          {view.plan.summary && <p>{view.plan.summary}</p>}
          {view.plan.steps.length > 0 && <ol>{view.plan.steps.map((step, index) => <li key={`${index}:${step}`}>{step}</li>)}</ol>}
        </WorkbenchSection>
      )}

      <WorkbenchSection title={t("workbenchVerification")}>
        <details className="aip-workbench__technical-details">
          <summary>{t("workbenchTechnicalDetails")}</summary>
          <EvidenceList evidence={view.evidence} t={t} />
        </details>
      </WorkbenchSection>

      {view.delivery.available && (
        <WorkbenchSection title={t("workbenchDelivery")}>
          {view.delivery.summary && <p>{view.delivery.summary}</p>}
          <ClaimList title={t("workbenchCompleted")} values={view.delivery.completed} tone="completed" />
          <ClaimList title={t("workbenchPartial")} values={view.delivery.partial} tone="partial" />
          <ClaimList title={t("workbenchFailed")} values={view.delivery.failed} tone="failed" />
          <ClaimList title={t("workbenchUnknown")} values={view.delivery.unknown} tone="unknown" />
          {view.delivery.risks.length > 0 && <ListBlock title={t("workbenchRisks")} values={view.delivery.risks} />}
          {view.delivery.rollback && <p><strong>{t("workbenchRollback")}</strong>{view.delivery.rollback}</p>}
        </WorkbenchSection>
      )}
    </section>
  );
}

function ListBlock({ title, values }: { title?: string; values: string[] }) {
  return (
    <div className="aip-workbench__list-block">
      {title && <strong>{title}</strong>}
      <ul>{values.map((value, index) => <li key={`${index}:${value}`}>{value}</li>)}</ul>
    </div>
  );
}
