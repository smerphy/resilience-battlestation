import { useState } from "react";
import { request, useApp } from "../api";
import { Dialog, Field } from "../components";

export interface AttestItem {
  type: "entity" | "relationship";
  version_id: string;
}

export function AttestDialog(props: { items: AttestItem[]; summary: string; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [note, setNote] = useState("");
  const [days, setDays] = useState(90);

  return (
    <Dialog
      title="Attest"
      submitLabel="Attest"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, "/v1/attestations", {
          method: "POST",
          body: { items: props.items, note, valid_days: days },
        });
        props.onDone();
      }}
    >
      <p>
        You are confirming that {props.summary} is accurate as recorded. Your name and the time are stored with the attestation.
      </p>
      <Field label="Valid for">
        <select value={days} onChange={(e) => setDays(Number(e.target.value))}>
          <option value={30}>30 days</option>
          <option value={90}>90 days</option>
          <option value={180}>180 days</option>
          <option value={365}>1 year</option>
        </select>
      </Field>
      <Field label="Note (optional)" hint="For example, who you checked it with.">
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} />
      </Field>
    </Dialog>
  );
}
