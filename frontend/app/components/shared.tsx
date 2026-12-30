"use client";

import type { ReactNode } from "react";
import { CalendarDays, FolderOpen, GitPullRequest, Inbox, ListTodo, Mail, Sparkles } from "lucide-react";
import { Button } from "../../components/ui";
import { pretty } from "../api";

export const providerNames: Record<string, string> = {
  demo: "Demo",
  gmail: "Gmail",
  github: "GitHub",
  calendar: "Google Calendar",
  files: "Local files",
  chatgpt: "ChatGPT",
  claude: "Claude",
  manual: "Manual",
};

export const codingProviders = {
  codex: "OpenAI Codex",
  claude: "Claude Code",
  grok: "Grok Build",
  antigravity: "Google Antigravity",
} as const;

export const memoryAgents: Record<string, string> = {
  codex: "Codex",
  "claude-code": "Claude Code",
  cursor: "Cursor / Grok Build",
};

export type Notify = (message: string) => void;

export function formatErrorMessage(error: unknown, fallback = "Something went wrong"): string {
  return error instanceof Error ? error.message : fallback;
}

export const errorText = (error: unknown, fallback = "Something went wrong"): string =>
  formatErrorMessage(error, fallback);

export function Field({ label, title, children }: { label?: string; title?: string; children: ReactNode }) {
  return (
    <label className="field">
      <span>{label ?? title}</span>
      {children}
    </label>
  );
}

export function ErrorLine({ error, fallback = "Something went wrong" }: { error: unknown; fallback?: string }) {
  if (!error) return null;
  return (
    <p className="form-error" role="alert">
      {typeof error === "string" ? error : formatErrorMessage(error, fallback)}
    </p>
  );
}

export function Problem({ error, fallback = "Operation failed" }: { error: unknown; fallback?: string }) {
  return <ErrorLine error={error} fallback={fallback} />;
}

export function Empty({ title, text, children }: { title: string; text?: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <div className="empty-icon">
        <Inbox size={22} />
      </div>
      <strong>{title}</strong>
      {text && <p>{text}</p>}
      {children}
    </div>
  );
}

export function Badge({ state }: { state: string }) {
  return (
    <span className={"pill state-" + state}>
      <span />
      {pretty(state)}
    </span>
  );
}

export function SourceIcon({ provider, size = 16 }: { provider: string; size?: number }) {
  if (provider === "github" || provider === "issue" || provider === "pull") return <GitPullRequest size={size} />;
  if (provider === "calendar" || provider === "event") return <CalendarDays size={size} />;
  if (provider === "gmail" || provider === "mail") return <Mail size={size} />;
  if (provider === "files" || provider === "local_file") return <FolderOpen size={size} />;
  if (provider === "demo") return <Sparkles size={size} />;
  return <ListTodo size={size} />;
}

export function Pagination({
  page,
  size,
  count,
  setPage,
  showPageNumber = true,
  className = "inline",
  busy = false,
}: {
  page: number;
  size: number;
  count: number;
  setPage: (page: number) => void;
  showPageNumber?: boolean;
  className?: string;
  busy?: boolean;
}) {
  return (
    <div className={className}>
      <Button variant="outline" disabled={busy || page === 0} onClick={() => setPage(page - 1)}>
        Previous
      </Button>
      {showPageNumber && <span>Page {page + 1}</span>}
      <Button variant="outline" disabled={busy || count < size} onClick={() => setPage(page + 1)}>
        Next
      </Button>
    </div>
  );
}

export function Pages({ page, size, count, setPage }: { page: number; size: number; count: number; setPage: (page: number) => void }) {
  return <Pagination page={page} size={size} count={count} setPage={setPage} />;
}
