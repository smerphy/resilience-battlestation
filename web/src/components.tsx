import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import type { AttestationStatus, DecisionStatus } from "./types";

export function Dialog(props: {
  title: string;
  submitLabel: string;
  danger?: boolean;
  onClose: () => void;
  /** Resolves to close the dialog; a rejection is shown as the error. */
  onSubmit: () => Promise<void>;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    ref.current?.showModal();
  }, []);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await props.onSubmit();
      props.onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };

  return (
    <dialog ref={ref} onClose={props.onClose} className="dialog">
      <form onSubmit={submit}>
        <h2>{props.title}</h2>
        <div className="dialog-body">{props.children}</div>
        {error && (
          <p className="error" role="alert">
            {error}
          </p>
        )}
        <div className="dialog-actions">
          <button type="button" className="button" onClick={props.onClose} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className={props.danger ? "button danger" : "button primary"} disabled={busy}>
            {busy ? "Saving…" : props.submitLabel}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function Field(props: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label className="field">
      <span className="field-label">{props.label}</span>
      {props.children}
      {props.hint && <span className="field-hint">{props.hint}</span>}
    </label>
  );
}

const attestationText: Record<AttestationStatus, { icon: string; label: string }> = {
  current: { icon: "✓", label: "Attested" },
  expired: { icon: "!", label: "Attestation expired" },
  unattested: { icon: "○", label: "Not attested" },
};

/** Status is always an icon and a label, never colour alone. */
export function AttestationBadge(props: { status: AttestationStatus; compact?: boolean }) {
  const { icon, label } = attestationText[props.status];
  return (
    <span className={`badge attestation-${props.status}`} title={label}>
      <span aria-hidden="true">{icon}</span>
      {props.compact ? <span className="visually-hidden">{label}</span> : label}
    </span>
  );
}

const decisionText: Record<DecisionStatus, string> = {
  proposed: "Awaiting approval",
  approved: "Approved",
  rejected: "Rejected",
  withdrawn: "Withdrawn",
};

export function DecisionBadge(props: { status: DecisionStatus }) {
  return <span className={`badge decision-${props.status}`}>{decisionText[props.status]}</span>;
}

export function LoadState(props: { loading: boolean; error: string | null }) {
  if (props.error) {
    return (
      <p className="error" role="alert">
        {props.error}
      </p>
    );
  }
  if (props.loading) return <p className="muted">Loading…</p>;
  return null;
}
