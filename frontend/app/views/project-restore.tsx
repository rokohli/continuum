"use client";

import { useState, type ChangeEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Modal } from "../../components/modal";
import { Button } from "../../components/ui";
import { ApiError } from "../api";
import { Problem } from "../components/shared";
import { invalidateMemory } from "../query-keys";

export type ConflictMode = "report" | "skip" | "new-copy";

type RestoreCount = { create: number; skip: number; conflict: number };
type RestoreConflict = { type: string; sourceId: string; existingId?: string; detail: string };

export type RestoreResult = {
  valid: boolean;
  dryRun: boolean;
  conflictMode: ConflictMode;
  project: { action: string; sourceId: string; targetId: string; name: string; kind: string };
  counts: {
    sources: RestoreCount;
    memories: RestoreCount;
    entities: RestoreCount;
    relationships: RestoreCount;
    noteLinks: RestoreCount;
  };
  idMap: {
    project: Record<string, string>;
    entities: Record<string, string>;
    sources: Record<string, string>;
    memories: Record<string, string>;
  };
  conflicts: RestoreConflict[];
  warnings: string[];
  excluded: string[];
};

const MAX_SNAPSHOT_BYTES = 1 << 20;

const conflictLabels: Record<ConflictMode, string> = {
  report: "Report conflicts and stop",
  skip: "Skip existing records",
  "new-copy": "Create new copies",
};

const countRows: { key: keyof RestoreResult["counts"]; label: string }[] = [
  { key: "sources", label: "Sources" },
  { key: "memories", label: "Memories" },
  { key: "entities", label: "Entities" },
  { key: "relationships", label: "Relationships" },
  { key: "noteLinks", label: "Note links" },
];

async function postRestore(body: {
  snapshot: unknown;
  conflictMode: ConflictMode;
  dryRun: boolean;
  targetProjectId?: string;
}): Promise<{ status: number; data: RestoreResult }> {
  const response = await fetch("/api/projects/restore", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const data = await response.json().catch(() => null);
  if (response.status === 409 && data && Array.isArray(data.conflicts)) {
    return { status: 409, data: data as RestoreResult };
  }
  if (!response.ok) {
    throw new ApiError(response.status, data?.error ?? "Unable to validate snapshot", data?.code);
  }
  return { status: response.status, data: data as RestoreResult };
}

export function RestoreSnapshotModal({
  targetProject,
  onClose,
  onRestored,
}: {
  targetProject?: { id: string; name: string };
  onClose: () => void;
  onRestored: (projectId: string) => void;
}) {
  const client = useQueryClient();
  const [fileName, setFileName] = useState("");
  const [snapshot, setSnapshot] = useState<unknown>();
  const [conflictMode, setConflictMode] = useState<ConflictMode>("report");
  const [useTarget, setUseTarget] = useState(false);
  const [preview, setPreview] = useState<RestoreResult>();
  const [completed, setCompleted] = useState<RestoreResult>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();

  async function runPreview(nextSnapshot: unknown, nextMode: ConflictMode, nextUseTarget: boolean) {
    setBusy(true);
    setError(undefined);
    setCompleted(undefined);
    try {
      const { data } = await postRestore({
        snapshot: nextSnapshot,
        conflictMode: nextMode,
        dryRun: true,
        ...(nextUseTarget && targetProject ? { targetProjectId: targetProject.id } : {}),
      });
      setPreview(data);
    } catch (e) {
      setPreview(undefined);
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  async function handleFileChange(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    setCompleted(undefined);
    setPreview(undefined);
    setError(undefined);
    if (!file) {
      setFileName("");
      setSnapshot(undefined);
      return;
    }
    setFileName(file.name);
    if (file.size > MAX_SNAPSHOT_BYTES) {
      setSnapshot(undefined);
      setError(new Error("Snapshot file exceeds the 1 MiB limit."));
      return;
    }
    try {
      const parsed: unknown = JSON.parse(await file.text());
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        throw new Error("Snapshot file must contain a JSON object.");
      }
      setSnapshot(parsed);
      await runPreview(parsed, conflictMode, useTarget);
    } catch (e) {
      setSnapshot(undefined);
      setError(e instanceof Error ? e : new Error("Could not read snapshot JSON."));
    }
  }

  async function handleModeChange(nextMode: ConflictMode) {
    setConflictMode(nextMode);
    if (snapshot !== undefined) {
      await runPreview(snapshot, nextMode, useTarget);
    }
  }

  async function handleTargetToggle(checked: boolean) {
    setUseTarget(checked);
    if (snapshot !== undefined) {
      await runPreview(snapshot, conflictMode, checked);
    }
  }

  async function confirmRestore() {
    if (snapshot === undefined || !preview) return;
    setBusy(true);
    setError(undefined);
    try {
      const { status, data } = await postRestore({
        snapshot,
        conflictMode,
        dryRun: false,
        ...(useTarget && targetProject ? { targetProjectId: targetProject.id } : {}),
      });
      if (status === 409) {
        setPreview(data);
        setError(new Error("Conflicts block restore in report mode. Choose skip or new-copy to continue."));
        return;
      }
      setCompleted(data);
      setPreview(data);
      await invalidateMemory(client);
      onRestored(data.project.targetId);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  const reportBlocked = conflictMode === "report" && (preview?.conflicts.length ?? 0) > 0;
  const active = completed ?? preview;

  return (
    <Modal title="Restore project snapshot" close={onClose}>
      <div className="stack">
        <p className="muted">
          Upload a version 1 portable project snapshot (<code>.json</code>, up to 1 MiB and 1,000 records). Restoring starts with a dry-run preview and never modifies external connections or overwrites existing records.
        </p>
        <label className="field">
          <span>Snapshot JSON file</span>
          <input type="file" accept=".json,application/json" onChange={handleFileChange} disabled={busy} />
        </label>
        {fileName && <p className="muted">Selected file: {fileName}</p>}
        <label className="field">
          <span>Conflict handling</span>
          <select value={conflictMode} onChange={(e) => handleModeChange(e.target.value as ConflictMode)} disabled={busy || !!completed}>
            {(Object.entries(conflictLabels) as [ConflictMode, string][]).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </label>
        {targetProject && !completed && (
          <label className="inline">
            <input type="checkbox" checked={useTarget} onChange={(e) => handleTargetToggle(e.target.checked)} disabled={busy} />
            <span>Restore into current project ({targetProject.name})</span>
          </label>
        )}
        <Problem error={error} />
        {busy && <p role="status">Checking snapshot…</p>}
        {active && (
          <section className="stack flat-section" aria-label={completed ? "Restore summary" : "Dry-run preview"}>
            <div className="flat-section-head">
              <h3>{completed ? "Restore complete" : "Dry-run preview"}</h3>
              <p className="muted">
                Project: <strong>{active.project.name}</strong> ({active.project.kind}) · Action: {active.project.action}
              </p>
            </div>
            <table>
              <thead>
                <tr>
                  <th align="left">Record type</th>
                  <th align="right">Create</th>
                  <th align="right">Skip</th>
                  <th align="right">Conflict</th>
                </tr>
              </thead>
              <tbody>
                {countRows.map(({ key, label }) => {
                  const row = active.counts[key];
                  return (
                    <tr key={key}>
                      <td>{label}</td>
                      <td align="right">{row.create}</td>
                      <td align="right">{row.skip}</td>
                      <td align="right">{row.conflict}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            {active.conflicts.length > 0 && (
              <div className="stack">
                <h4>Conflicts ({active.conflicts.length})</h4>
                <ul>
                  {active.conflicts.map((conflict, idx) => (
                    <li key={`${conflict.type}-${conflict.sourceId}-${idx}`}>
                      <strong>{conflict.type}</strong>: {conflict.detail}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {active.warnings.length > 0 && (
              <div className="stack">
                <h4>Notes</h4>
                <ul>
                  {active.warnings.map((warning, idx) => (
                    <li key={idx} className="muted">
                      {warning}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <div className="stack">
              <h4>Excluded from snapshot</h4>
              <ul>
                {active.excluded.map((item) => (
                  <li key={item} className="muted">
                    {item}
                  </li>
                ))}
              </ul>
            </div>
          </section>
        )}
        <div className="inline">
          {completed ? (
            <Button onClick={onClose}>
              Done
            </Button>
          ) : (
            <>
              <Button variant="ghost" onClick={onClose} disabled={busy}>
                Cancel
              </Button>
              <Button onClick={confirmRestore} disabled={busy || !preview || !preview.valid || reportBlocked}>
                Restore snapshot
              </Button>
            </>
          )}
        </div>
      </div>
    </Modal>
  );
}
