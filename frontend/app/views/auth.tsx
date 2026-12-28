"use client";

import { useState, type FormEvent } from "react";
import { Activity } from "lucide-react";
import { Button, Input } from "../../components/ui";
import { api } from "../api";
import { Field, errorText } from "../components/shared";

export function Brand() {
  return (
    <div className="brand">
      <span className="brand-symbol" aria-hidden="true" />
      <strong>Continuum</strong>
    </div>
  );
}

export function Auth({ done }: { done: () => void }) {
  const [mode, setMode] = useState("register"),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError("");
    const form = new FormData(e.currentTarget);
    const email = String(form.get("email") ?? "").trim();
    const password = String(form.get("password") ?? "");
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
      setError("Invalid email address");
      return;
    }
    if (password.length < 12) {
      setError("Use at least 12 characters");
      return;
    }
    setBusy(true);
    try {
      await api("auth/" + mode, "POST", { email, password });
      done();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <main className="auth">
      <div className="auth-pane">
        <Brand />
        <div className="auth-copy">
          <div className="auth-symbol">
            <Activity size={70} />
          </div>
          <h1>Keep track of what’s still open.</h1>
          <p>Find decisions in your connected sources, review commitments, and approve next steps from one local workspace.</p>
        </div>
        <small>Personal memory and task management</small>
      </div>
      <div className="auth-form">
        <div>
          <h1>{mode === "register" ? "Create your local account" : "Sign in"}</h1>
          <p>{mode === "register" ? "Connect your accounts or try sample data." : "Open your Continuum workspace."}</p>
          <form onSubmit={submit}>
            <Field label="Email address">
              <Input type="email" name="email" placeholder="you@example.com" autoComplete="email" required />
            </Field>
            <Field label="Password">
              <Input
                type="password"
                name="password"
                minLength={12}
                maxLength={256}
                autoComplete={mode === "register" ? "new-password" : "current-password"}
                placeholder="At least 12 characters"
                required
              />
            </Field>
            {error && (
              <p className="form-error" role="alert">
                {error}
              </p>
            )}
            <Button disabled={busy} type="submit">
              {busy ? "Please wait…" : mode === "register" ? "Create account" : "Sign in"}
            </Button>
          </form>
          <Button
            variant="ghost"
            onClick={() => {
              setMode(mode === "register" ? "login" : "register");
              setError("");
            }}
          >
            {mode === "register" ? "Already have an account? Sign in" : "Create a local account"}
          </Button>
        </div>
      </div>
    </main>
  );
}
