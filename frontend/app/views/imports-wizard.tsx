"use client";

import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Choices } from "../../components/choices";
import { Button, Input, Textarea } from "../../components/ui";
import { api, date, pretty, safeLink, type Memory } from "../api";
import { Pages, Problem } from "../components/shared";
import { invalidateImports, qk } from "../query-keys";

export type Batch = {
  id: string;
  provider: string;
  filename: string;
  status: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  raw_expires?: string;
  error: string;
  skipped_files: number;
  conversations: number;
  selected: number;
  messages_selected: number;
  messages_processed: number;
  memories: number;
  tasks: number;
  duplicates: number;
  reserved_cents: number;
  failed_attempts: number;
  failures: number;
  extract: boolean;
  inference: string;
  model: string;
};

type ImportItem = {
  id: string;
  title: string;
  category: string;
  messages: number;
  reference_messages: number;
  created_at?: string;
  updated_at?: string;
  selected: boolean;
};

type ImportMemory = Memory & {
  fact_type: string;
  decision_state: string;
  resolution?: string;
  corroboration: number;
  similar?: string;
};

const importProviderName = (value: string) => (value === "chatgpt" ? "ChatGPT" : "Claude");
const processing = (status?: string) => status === "queued" || status === "running";

export function ImportSettings({ notify }: { notify: (text: string) => void }) {
  const client = useQueryClient();
  const [batch, setBatch] = useState("");
  const [mode, setMode] = useState("file");
  const [importing, setImporting] = useState(false);
  const [retaining, setRetaining] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [page, setPage] = useState(0);
  const history = useQuery({
    queryKey: [...qk.imports, page],
    queryFn: () => api<Batch[]>("imports?offset=" + page * 50),
    refetchInterval: (query) => (query.state.data?.some((b) => processing(b.status)) ? 3000 : false),
  });

  async function preview(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const values = new FormData(event.currentTarget);
    const file = values.get("file");
    const body = mode === "text" ? String(values.get("summary") ?? "") : file;
    if (typeof body !== "string" && !(body instanceof File && body.size)) return;
    const params = new URLSearchParams({
      provider: String(values.get("provider")),
      filename: body instanceof File ? body.name : "memory.txt",
      summary: String(mode !== "file"),
      retain: String(values.get("retain") ?? 0),
    });
    setBusy(true);
    setError(undefined);
    try {
      const result = await api<{ id: string }>(
        "imports?" + params,
        "POST",
        body instanceof File ? body : new Blob([body], { type: "text/plain" }),
      );
      setBatch(result.id);
      setImporting(false);
      setRetaining(false);
      setMode("file");
      setPage(0);
      await invalidateImports(client);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="settings-section stack" id="data-memory" aria-label="Imported data">
      <div className="settings-row">
        <div>
          <h2>Imported data</h2>
          <p className="muted">Bring in AI conversations and memory summaries.</p>
        </div>
        <Button
          variant="outline"
          aria-expanded={importing}
          disabled={busy}
          onClick={() => {
            setBatch("");
            setImporting((value) => !value);
          }}
        >
          {importing ? "Cancel import" : "Import data"}
        </Button>
      </div>
      {importing && (
        <form className="stack" onSubmit={preview} aria-label="Preview an AI import">
          <div className="form-grid">
            <Choices label="Source app" name="provider" defaultValue="chatgpt" options={[["chatgpt", "ChatGPT"], ["claude", "Claude"]]} />
            <Choices
              label="Data"
              value={mode}
              onChange={setMode}
              options={[
                ["file", "Conversation export"],
                ["summary", "Memory summary file"],
                ["text", "Paste a memory summary"],
              ]}
            />
          </div>
          {mode === "text" ? (
            <label className="field">
              <span>Memory summary</span>
              <Textarea name="summary" required maxLength={500000} />
            </label>
          ) : (
            <label className="field">
              <span>{mode === "file" ? "Conversation export file" : "Memory summary file"}</span>
              <Input type="file" name="file" required accept={mode === "file" ? ".zip,.json" : ".txt,.md,.json"} />
            </label>
          )}
          <label className="check">
            <input type="checkbox" checked={retaining} onChange={(e) => setRetaining(e.target.checked)} /> Keep an encrypted copy of the original
          </label>
          {retaining && <Choices label="Keep the encrypted original for" name="retain" defaultValue="7" options={[["7", "7 days"], ["30", "30 days"]]} />}
          <Problem error={error} />
          <div>
            <Button type="submit" disabled={busy}>
              {busy ? "Reading export…" : "Preview import"}
            </Button>
          </div>
        </form>
      )}
      {batch && <ImportBatch key={batch} id={batch} notify={notify} close={() => setBatch("")} />}
      <div className="stack">
        <Problem error={history.error} />
        {history.data?.length === 0 && <p>No imports yet.</p>}
        <ul className="history">
          {history.data?.map((b) => (
            <li key={b.id}>
              <div>
                <strong>
                  {importProviderName(b.provider)} · {b.filename}
                </strong>
                <br />
                <small>
                  {date(b.created_at, true)} · {pretty(b.status)} · {b.conversations} items · {b.memories} memories
                </small>
              </div>
              <Button
                variant="outline"
                onClick={() => {
                  setBatch(b.id);
                  setImporting(false);
                }}
              >
                View import
              </Button>
            </li>
          ))}
        </ul>
        {(page > 0 || (history.data?.length ?? 0) >= 50) && <Pages page={page} size={50} count={history.data?.length ?? 0} setPage={setPage} />}
      </div>
    </section>
  );
}

function ImportBatch({ id, notify, close }: { id: string; notify: (text: string) => void; close: () => void }) {
  const client = useQueryClient();
  const [page, setPage] = useState(0),
    [reviewPage, setReviewPage] = useState(0);
  const [category, setCategory] = useState(""),
    [all, setAll] = useState(true),
    [exceptions, setExceptions] = useState<string[]>([]);
  const [busy, setBusy] = useState(false),
    [review, setReview] = useState(false),
    [deleting, setDeleting] = useState(false),
    [reprocess, setReprocess] = useState(false);
  const [inference, setInference] = useState("off"),
    [error, setError] = useState<unknown>();
  const [processingDetails, setProcessingDetails] = useState(false),
    [processingOptions, setProcessingOptions] = useState(false);
  const [editing, setEditing] = useState<ImportMemory>();
  const batch = useQuery({
    queryKey: [...qk.importBatch, id, page, category],
    queryFn: () => api<Batch & { items: ImportItem[] }>(`imports/${id}?offset=${page * 100}&category=${category}`),
    refetchInterval: (query) => (processing(query.state.data?.status) ? 1500 : false),
  });
  const memories = useQuery({
    queryKey: [...qk.importMemories, id, reviewPage],
    queryFn: () => api<ImportMemory[]>(`imports/${id}/memories?offset=${reviewPage * 50}`),
    enabled: review,
  });
  const b = batch.data;
  const canConfigure = b && (b.status === "preview" || reprocess);
  const canRetry = b && ["cancelled", "failed", "paused", "pending"].includes(b.status);
  const shownItems = b?.items.filter((item) => b.status === "preview" || item.selected) ?? [];
  async function mutate(path: string, method: string, body: unknown, success: string) {
    setBusy(true);
    setError(undefined);
    try {
      await api(path, method, body);
      await invalidateImports(client);
      notify(success);
      return true;
    } catch (e) {
      setError(e);
      return false;
    } finally {
      setBusy(false);
    }
  }
  async function configure(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const action = b?.status === "preview" ? "start" : canRetry && !reprocess ? "retry" : "reprocess";
    const opts = {
      all,
      category,
      exclude: exceptions,
      extract: data.has("extract"),
      inference,
      model: String(data.get("model") ?? ""),
      cloudConsent: data.has("cloudConsent"),
      tokenBudget: Number(data.get("tokenBudget") ?? 0),
      costBudget: Number(data.get("costBudget") ?? 0),
    };
    if (await mutate(`imports/${id}/${action}`, "POST", opts, "Import queued")) setReprocess(false);
  }
  return (
    <div className="connection-detail stack import-detail" role="region" aria-label="Import details">
      <div className="inline">
        <h3>{b?.filename ?? "Import details"}</h3>
        <Button variant="ghost" onClick={close}>
          Close details
        </Button>
      </div>
      <Problem error={batch.error || error} />
      {b && (
        <>
          <p role="status">
            {importProviderName(b.provider)} · {pretty(b.status)}
            {b.error && " · " + b.error}
          </p>
          <p>
            {b.conversations} items · {b.memories} memories{b.failed_attempts > 0 && " · " + b.failed_attempts + " attempts failed"}
          </p>
          {b.status !== "preview" && (
            <div>
              <Button variant="ghost" aria-expanded={processingDetails} onClick={() => setProcessingDetails((value) => !value)}>
                {processingDetails ? "Hide processing details" : "Processing details"}
              </Button>
            </div>
          )}
          {processingDetails && (
            <dl className="import-stats">
              <div>
                <dt>Messages processed</dt>
                <dd>
                  {b.messages_processed} / {b.messages_selected}
                </dd>
              </div>
              <div>
                <dt>Suggested tasks</dt>
                <dd>{b.tasks}</dd>
              </div>
              <div>
                <dt>Duplicate messages</dt>
                <dd>{b.duplicates}</dd>
              </div>
              <div>
                <dt>Processing failures</dt>
                <dd>
                  {b.failures} excerpts · {b.failed_attempts} attempts
                </dd>
              </div>
              <div>
                <dt>Estimated cost</dt>
                <dd>{b.reserved_cents}¢</dd>
              </div>
              {b.started_at && b.completed_at && (
                <div>
                  <dt>Elapsed</dt>
                  <dd>{Math.round((Date.parse(b.completed_at) - Date.parse(b.started_at)) / 1000)}s</dd>
                </div>
              )}
            </dl>
          )}
          {processing(b.status) && b.messages_selected > 0 && (
            <progress aria-label="Messages processed" value={b.messages_processed} max={b.messages_selected} />
          )}
          {b.skipped_files > 0 && <p>{b.skipped_files} files were skipped. Attachments and unsupported files are excluded.</p>}
          {b.raw_expires && <p>Encrypted original retained until {date(b.raw_expires, true)}.</p>}
          <div className="inline">
            <Choices
              label="Category"
              value={category}
              onChange={(value) => {
                setCategory(value);
                setPage(0);
                setExceptions([]);
              }}
              options={[
                ["", "All data"],
                ["conversation", "Conversations"],
                ["summary", "Memory summaries"],
              ]}
            />
            {b.status === "preview" && (
              <label>
                <input
                  type="checkbox"
                  checked={all}
                  onChange={(e) => {
                    setAll(e.target.checked);
                    setExceptions([]);
                  }}
                />{" "}
                Select all in this category
              </label>
            )}
          </div>
          <ul className="history">
            {shownItems.map((item) => (
              <li key={item.id}>
                <div>
                  {b.status === "preview" ? (
                    <label>
                      <input
                        type="checkbox"
                        checked={all !== exceptions.includes(item.id)}
                        onChange={() =>
                          setExceptions((prior) => (prior.includes(item.id) ? prior.filter((key) => key !== item.id) : [...prior, item.id]))
                        }
                      />{" "}
                      {item.title}
                    </label>
                  ) : (
                    <a href={`/?view=memory&conversation=${item.id}`}>{item.title}</a>
                  )}
                  <br />
                  <small>
                    {pretty(item.category)} · {item.messages} messages · {date(item.created_at, true)}
                    {item.reference_messages > 0 && ` · ${item.reference_messages} with content references`}
                  </small>
                </div>
              </li>
            ))}
          </ul>
          {(page > 0 || b.items.length >= 100) && <Pages page={page} size={100} count={b.items.length} setPage={setPage} />}
          {canConfigure && (
            <form className="stack" onSubmit={configure}>
              <label>
                <input name="extract" type="checkbox" defaultChecked={b.extract} /> Extract memories and historical task suggestions
              </label>
              <div>
                <Button type="button" variant="ghost" aria-expanded={processingOptions} onClick={() => setProcessingOptions((value) => !value)}>
                  {processingOptions ? "Hide processing options" : "Processing options"}
                </Button>
              </div>
              <div className="form-grid" hidden={!processingOptions && inference === "off"}>
                <Choices
                  label="Extraction"
                  value={inference}
                  onChange={setInference}
                  options={[
                    ["off", "Local rules"],
                    ["ollama", "Local Ollama and rules"],
                    ["cloud", "Cloud model and local rules"],
                  ]}
                />
                {inference !== "off" && (
                  <>
                    <label className="field">
                      <span>Model override</span>
                      <Input name="model" defaultValue={b.model} placeholder="Use settings model" />
                    </label>
                    <label className="field">
                      <span>Import token budget (0 for unlimited)</span>
                      <Input name="tokenBudget" type="number" min={0} max={1000000000} defaultValue={0} />
                    </label>
                  </>
                )}
                {inference === "cloud" && (
                  <label className="field">
                    <span>Import cost budget (cents)</span>
                    <Input name="costBudget" type="number" min={1} required />
                  </label>
                )}
              </div>
              {inference === "cloud" && (
                <label>
                  <input name="cloudConsent" type="checkbox" required /> Send selected chat excerpts and preceding turns to the configured cloud model
                  for this import.
                </label>
              )}
              <Button type="submit" disabled={busy || (!all && !exceptions.length && b.status === "preview")}>
                {b.status === "preview" ? "Start import" : canRetry ? "Resume processing" : "Reprocess import"}
              </Button>
            </form>
          )}
          <div className="inline">
            {processing(b.status) && (
              <Button variant="outline" disabled={busy} onClick={() => void mutate(`imports/${id}/cancel`, "POST", undefined, "Import cancelled")}>
                Cancel processing
              </Button>
            )}
            {!processing(b.status) && b.status !== "preview" && (
              <Button
                variant="outline"
                onClick={() => {
                  setInference(b.inference);
                  setReprocess((value) => !value);
                }}
              >
                {canRetry ? "Retry / change model" : "Reprocess"}
              </Button>
            )}
            {b.status !== "preview" && (
              <Button variant="outline" onClick={() => setReview((value) => !value)}>
                {review ? "Hide extracted memories" : "Review extracted memories"}
              </Button>
            )}
            <Button variant="danger" onClick={() => setDeleting((value) => !value)}>
              Delete import
            </Button>
          </div>
          {deleting && (
            <div className="stack">
              <p>Delete this import and data supported only by it? Evidence shared with other imports will be retained.</p>
              <div className="inline">
                <Button
                  variant="danger"
                  disabled={busy}
                  onClick={async () => {
                    if (await mutate(`imports/${id}/delete`, "POST", undefined, "Import deleted")) close();
                  }}
                >
                  Confirm deletion
                </Button>
                <Button variant="outline" onClick={() => setDeleting(false)}>
                  Keep import
                </Button>
              </div>
            </div>
          )}
          {review && (
            <div className="stack">
              <Problem error={memories.error} />
              {memories.data?.length === 0 && <p>No extracted memories yet.</p>}
              <ul className="history">
                {memories.data?.map((m) => (
                  <li key={m.id}>
                    <div>
                      <strong>{m.statement}</strong>
                      <br />
                      <small>
                        {pretty(m.fact_type || m.category)}
                        {m.resolution && " · " + pretty(m.resolution)}
                        {m.corroboration > 0 && ` · ${m.corroboration} other matching observations`}
                        {m.invalidated_at && " · Prior version"}
                      </small>
                      <br />
                      {safeLink(m.url) && <a href={safeLink(m.url)}>View source</a>}
                      {safeLink(m.similar) && (
                        <>
                          {" "}
                          · <a href={safeLink(m.similar)}>Compare similar source</a>
                        </>
                      )}
                    </div>
                    {!m.invalidated_at && (
                      <div className="inline">
                        <Button variant="ghost" onClick={() => setEditing(m)}>
                          Correct
                        </Button>
                        <Button variant="ghost" disabled={busy} onClick={() => void mutate("memory/" + m.id, "DELETE", undefined, "Memory dismissed")}>
                          Dismiss
                        </Button>
                      </div>
                    )}
                  </li>
                ))}
              </ul>
              {(reviewPage > 0 || (memories.data?.length ?? 0) >= 50) && (
                <Pages page={reviewPage} size={50} count={memories.data?.length ?? 0} setPage={setReviewPage} />
              )}
            </div>
          )}
          {editing && (
            <form
              className="stack"
              onSubmit={async (e) => {
                e.preventDefault();
                const statement = String(new FormData(e.currentTarget).get("statement") ?? "");
                if (await mutate("memory/" + editing.id, "PATCH", { statement }, "Memory corrected")) setEditing(undefined);
              }}
            >
              <label className="field">
                <span>Corrected memory</span>
                <Textarea name="statement" required maxLength={3000} defaultValue={editing.statement} />
              </label>
              <div className="inline">
                <Button type="submit" disabled={busy}>
                  Save correction
                </Button>
                <Button type="button" variant="outline" onClick={() => setEditing(undefined)}>
                  Cancel correction
                </Button>
              </div>
            </form>
          )}
        </>
      )}
    </div>
  );
}
