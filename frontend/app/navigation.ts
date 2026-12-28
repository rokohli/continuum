"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { Database, Home, MessageSquareText, Share2 } from "lucide-react";
import type { View } from "./api";

export const nav = [
  { key: "home", name: "Home", icon: Home },
  { key: "threads", name: "Threads", icon: MessageSquareText },
  { key: "memory", name: "Memory", icon: Database },
  { key: "agent", name: "Agents", icon: Share2 },
] as const;

export const labels: Record<View, { title: string; description: string }> = {
  home: { title: "Home", description: "" },
  threads: { title: "Threads", description: "" },
  prepare: { title: "Prepare", description: "Review what Continuum noticed and decide what to prepare." },
  loops: { title: "Commitments", description: "Track commitments and suggested next steps." },
  memory: { title: "Memory", description: "Find decisions, conversations, and events." },
  agent: { title: "Agents", description: "Review checkpoints, follow running work, and verify outcomes." },
  coding: { title: "Coding sessions", description: "Review coding results and suggested changes." },
  connections: { title: "Connections", description: "Choose the accounts and sources Continuum can access." },
  settings: { title: "Settings", description: "Manage privacy, connections, and how Continuum helps." },
};

export const settingsSections = [
  { id: "models-privacy", label: "General", description: "Manage your local workspace, work hours, and approval settings." },
  { id: "connections", label: "Sources", description: "See what Continuum can read, when it last synced, and which permissions each source has." },
  { id: "folders", label: "Local files", description: "Choose which folders Continuum can index and review its searchable files." },
  { id: "models", label: "AI and models", description: "Configure local reasoning, optional hosted help, and the default coding provider." },
  { id: "monitoring", label: "Assistance", description: "Choose what Continuum notices or prepares while you work." },
  { id: "setup", label: "Get started", description: "Give Continuum useful context and try your first request." },
  { id: "advanced", label: "Advanced", description: "Manage monitoring schedules and inspect the system health and audit log." },
] as const;

export type SettingsSection = (typeof settingsSections)[number]["id"];

const NAVIGATION_EVENT = "continuum:navigation";
const PROJECT_UUID_RE = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

export function lowerView(search?: string): View {
  const query = search ?? (typeof window === "undefined" ? "" : window.location.search);
  const v = new URLSearchParams(query).get("view");
  return v === "activity"
    ? "agent"
    : v === "connections"
      ? "settings"
      : v && Object.hasOwn(labels, v)
        ? (v as View)
        : "home";
}

export function settingsSectionFromURL(search?: string, hash?: string): SettingsSection {
  if (typeof window === "undefined" && search === undefined && hash === undefined) return "models-privacy";
  const query = new URLSearchParams(search ?? window.location.search);
  const rawHash = hash ?? window.location.hash;
  const id = rawHash.startsWith("#") ? rawHash.slice(1) : rawHash;
  if (query.has("connectAgent") || id === "data-memory" || (!id && query.get("view") === "connections")) return "connections";
  if (id === "account") return "models-privacy";
  return settingsSections.find((section) => section.id === id)?.id ?? "models-privacy";
}

export type AppLocationSnapshot = {
  pathname: string;
  search: string;
  hash: string;
  threadDraft?: string;
};

function readLocation(): AppLocationSnapshot {
  if (typeof window === "undefined") {
    return { pathname: "/", search: "", hash: "" };
  }
  const threadDraft = typeof window.history.state?.threadDraft === "string" ? window.history.state.threadDraft : undefined;
  return {
    pathname: window.location.pathname,
    search: window.location.search,
    hash: window.location.hash,
    threadDraft,
  };
}

function notifyNavigation() {
  if (typeof window !== "undefined") {
    window.dispatchEvent(new Event(NAVIGATION_EVENT));
  }
}

export function pushAppUrl(url: string, state: Record<string, unknown> = {}) {
  if (typeof window === "undefined") return;
  window.history.pushState(state, "", url);
  notifyNavigation();
}

export function replaceAppUrl(url: string, state: Record<string, unknown> = window.history.state ?? {}) {
  if (typeof window === "undefined") return;
  window.history.replaceState(state, "", url);
  notifyNavigation();
}

export function useAppNavigation() {
  const [navState, setNavState] = useState<{ location: AppLocationSnapshot; popVersion: number; ready: boolean }>(() => ({
    location: { pathname: "/", search: "", hash: "" },
    popVersion: 0,
    ready: false,
  }));

  useEffect(() => {
    const sync = (isPop = false) =>
      setNavState((prev) => ({
        location: readLocation(),
        popVersion: isPop ? prev.popVersion + 1 : prev.popVersion,
        ready: true,
      }));
    const onPop = () => sync(true);
    const onNav = () => sync(false);
    sync(true);
    window.addEventListener("popstate", onPop);
    window.addEventListener("hashchange", onNav);
    window.addEventListener(NAVIGATION_EVENT, onNav);
    return () => {
      window.removeEventListener("popstate", onPop);
      window.removeEventListener("hashchange", onNav);
      window.removeEventListener(NAVIGATION_EVENT, onNav);
    };
  }, []);

  const location = navState.location;
  const params = useMemo(() => new URLSearchParams(location.search), [location.search]);
  const view = useMemo(() => lowerView(location.search), [location.search]);
  const settingsSection = useMemo(
    () => settingsSectionFromURL(location.search, location.hash),
    [location.search, location.hash],
  );
  const memoryParams = useMemo(() => {
    const requestedProject = params.get("project") ?? "";
    const project = PROJECT_UUID_RE.test(requestedProject) ? requestedProject : "";
    return {
      source: params.get("source") ?? "",
      conversation: params.get("conversation") ?? "",
      project,
      panel: params.get("panel") ?? "",
    };
  }, [params]);

  const pushUrl = useCallback((url: string, state: Record<string, unknown> = {}) => {
    pushAppUrl(url, state);
  }, []);

  const replaceUrl = useCallback((url: string, state: Record<string, unknown> = window.history.state ?? {}) => {
    replaceAppUrl(url, state);
  }, []);

  return {
    ready: navState.ready,
    popVersion: navState.popVersion,
    location,
    params,
    view,
    settingsSection,
    memoryParams,
    pushUrl,
    replaceUrl,
  };
}
