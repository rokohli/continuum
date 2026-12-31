"use client";

import { useEffect, useRef, useState, type SetStateAction } from "react";
import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, Menu, Plus, Search, Settings2, X } from "lucide-react";
import { Modal } from "../components/modal";
import { Button, Input } from "../components/ui";
import { ActionInbox, Assistant, type Turn } from "./assistant";
import { RunReview } from "./action-review";
import {
  ApiError,
  api,
  pretty,
  type AssistantThread,
  type Connection,
  type Settings,
  type Summary,
  type View,
} from "./api";
import { errorText, providerNames } from "./components/shared";
import { MemoryView } from "./memory";
import { labels, lowerView, nav, useAppNavigation } from "./navigation";
import { PersonalActions } from "./personal-actions";
import { BriefingGroups, MonitoringSummary, ProactiveSettings, useBriefing, type BriefingPlan } from "./proactive";
import { invalidateDemo, qk } from "./query-keys";
import { Auth, Brand } from "./views/auth";
import { Runs, DraftSheet } from "./views/coding-runs";
import { Loops, TaskEditor, TaskSheet } from "./views/commitments";
import { ConnectionsAndData, SettingsSections } from "./views/settings";

export default function Workspace() {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 3000 } } }));
  return (
    <QueryClientProvider client={client}>
      <Shell />
    </QueryClientProvider>
  );
}

function Shell() {
  const { ready, popVersion, location, params: routeParams, view, memoryParams, pushUrl, replaceUrl } = useAppNavigation();
  const [notice, setNotice] = useState("");
  const [turnsByThread, setTurnsByThread] = useState<Record<string, Turn[]>>({});
  const [activeThread, setActiveThread] = useState("");
  const draftSequence = useRef(0);
  const newDraft = () => "draft-" + Date.now() + "-" + ++draftSequence.current;
  const [homeDraft, setHomeDraft] = useState("draft-0");
  const [draftProject, setDraftProject] = useState<string>();
  const selectedThread = useRef("");
  const [task, setTask] = useState("");
  const [newTask, setNewTask] = useState<string | null>(null);
  const [run, setRun] = useState("");
  const [workflowTask, setWorkflowTask] = useState("");
  const [selection, select] = useState<{ id: string; kind: "workflow" | "run" }>();
  const [planner, setPlanner] = useState(false);
  const [command, setCommand] = useState(false);
  const [mobileNav, setMobileNav] = useState(false);
  const [offline, setOffline] = useState(false);
  const [memoryQuery, setMemoryQuery] = useState("");
  const [focusApprovals, setFocusApprovals] = useState(false);
  const [appearance, setAppearance] = useState<"system" | "dark" | "light">("system");
  const [briefingPlan, setBriefingPlan] = useState<BriefingPlan>();
  const [draft, setDraft] = useState<{ task?: string; tool?: string; parentRun?: string }>();
  const oauthHandled = useRef(false);
  const client = useQueryClient();
  const me = useQuery({ queryKey: qk.me, queryFn: () => api<{ email: string; id: string }>("me") });
  const threads = useQuery({ queryKey: qk.assistantThreads, queryFn: () => api<AssistantThread[]>("assistant/threads"), enabled: !!me.data });
  const conversationKey = view === "home" ? homeDraft : activeThread || threads.data?.[0]?.id || "";
  const threadId = conversationKey && !conversationKey.startsWith("draft-") ? conversationKey : undefined;
  const listedThread = threads.data?.find((item) => item.id === threadId);
  const threadDetail = useQuery({
    queryKey: [...qk.assistantThreads, "detail", threadId],
    queryFn: () => api<AssistantThread[]>("assistant/threads?id=" + threadId),
    enabled: view === "threads" && !!threadId && threads.isSuccess && !listedThread,
  });
  const currentThread = listedThread ?? threadDetail.data?.[0];
  const savedTurns = useQuery({
    queryKey: [...qk.assistantTurns, threadId],
    queryFn: () =>
      api<{ id: number; question: string; reply: NonNullable<Turn["answer"]> & { run?: string; question?: boolean } }[]>(
        "assistant/turns?thread=" + threadId,
      ),
    enabled: !!me.data && !!threadId && view === "threads",
  });
  const persisted =
    savedTurns.data?.map((item) => ({
      question: item.question,
      turnId: item.id,
      answer: item.reply,
      workflow: item.reply.workflow,
      run: item.reply.run,
      clarification: item.reply.question,
    })) ?? [];
  const promotedThreads = useRef<Record<string, string>>({});
  const resolveThreadKey = (key: string) => {
    let current = key;
    while (promotedThreads.current[current] && promotedThreads.current[current] !== current) {
      current = promotedThreads.current[current];
    }
    return current;
  };
  const turns = turnsByThread[conversationKey] ?? persisted;
  function setTurns(update: SetStateAction<Turn[]>) {
    const target = resolveThreadKey(conversationKey);
    setTurnsByThread((previous) => {
      const current = previous[target] ?? (target === conversationKey ? persisted : []);
      return { ...previous, [target]: typeof update === "function" ? update(current) : update };
    });
  }
  function setThread(id: string) {
    selectedThread.current = id;
    setActiveThread(id);
  }
  function savedThread(result: AssistantThread) {
    if (!threadId) {
      promotedThreads.current[conversationKey] = result.id;
      setTurnsByThread((previous) => {
        const next = { ...previous, [result.id]: previous[conversationKey] ?? [] };
        delete next[conversationKey];
        return next;
      });
      if (conversationKey === homeDraft) setHomeDraft(newDraft());
      if (selectedThread.current === conversationKey && lowerView() === "threads") {
        setThread(result.id);
        replaceUrl("/?view=threads&thread=" + encodeURIComponent(result.id), {});
      }
    }
    client.setQueryData<AssistantThread[]>(qk.assistantThreads, (previous) => [
      { ...previous?.find((item) => item.id === result.id), ...result },
      ...(previous ?? []).filter((item) => item.id !== result.id),
    ]);
    void client.invalidateQueries({ queryKey: qk.assistantThreads });
    void client.invalidateQueries({ queryKey: [...qk.assistantTurns, result.id] });
  }
  async function clearTurns() {
    if (!threadId) {
      setTurns([]);
      return;
    }
    await api("assistant/turns?thread=" + threadId, "DELETE");
    client.setQueryData([...qk.assistantTurns, threadId], []);
    setTurns([]);
    void client.invalidateQueries({ queryKey: qk.assistantThreads });
  }
  async function renameThread(title: string) {
    if (!threadId) return;
    await api("assistant/threads/" + threadId, "PATCH", { title });
    await client.invalidateQueries({ queryKey: qk.assistantThreads });
  }
  async function deleteThread() {
    if (!threadId) return;
    await api("assistant/threads/" + threadId, "DELETE");
    client.setQueryData<AssistantThread[]>(qk.assistantThreads, (previous) => previous?.filter((item) => item.id !== threadId));
    setTurnsByThread((previous) => {
      const next = { ...previous };
      delete next[threadId];
      return next;
    });
    navigate("threads");
    void client.invalidateQueries({ queryKey: qk.assistantThreads });
  }
  const briefing = useBriefing(!!me.data);
  const projects = useQuery({ queryKey: [...qk.projects, 0], queryFn: () => api<{ id: string; name: string }[]>("projects?offset=0"), enabled: !!me.data });
  useEffect(() => {
    const saved = localStorage.getItem("continuum-appearance");
    if (saved === "dark" || saved === "light") setAppearance(saved);
    const sync = () => setOffline(!navigator.onLine);
    sync();
    window.addEventListener("online", sync);
    window.addEventListener("offline", sync);
    return () => {
      window.removeEventListener("online", sync);
      window.removeEventListener("offline", sync);
    };
  }, []);
  useEffect(() => {
    document.documentElement.dataset.appearance = appearance;
  }, [appearance]);
  function updateAppearance(next: typeof appearance) {
    setAppearance(next);
    localStorage.setItem("continuum-appearance", next);
  }
  const connections = useQuery({ queryKey: qk.connections, queryFn: () => api<Connection[]>("connections"), enabled: !!me.data });
  const connected = connections.data?.filter((item) => item.status === "connected" && item.provider !== "demo");
  const activeSources = [...new Set(connected?.map((item) => item.provider))];
  const summary = useQuery({ queryKey: qk.overview, queryFn: () => api<Summary>("overview"), enabled: !!me.data });

  useEffect(() => {
    if (!ready || popVersion === 0) return;
    const params = new URLSearchParams(location.search);
    const selected = params.get("thread");
    const currentView = lowerView(location.search);
    if (currentView === "home") setHomeDraft(newDraft());
    const isDraft = selected === "new" || (!selected && currentView === "threads" && params.has("project"));
    const restored = location.threadDraft;
    setThread(isDraft ? (typeof restored === "string" && restored.startsWith("draft-") ? restored : newDraft()) : (selected ?? ""));
    setDraftProject(params.get("project") ?? undefined);
    setMemoryQuery("");
    setTask("");
    setRun("");
    setDraft(undefined);
    setNewTask(null);
    setWorkflowTask("");
    select(undefined);
    setBriefingPlan(undefined);
    setPlanner(false);
    setMobileNav(false);
    setCommand(false);

    if (!oauthHandled.current) {
      oauthHandled.current = true;
      const oauth = params.get("oauth");
      if (oauth) {
        setNotice(oauth === "connected" ? "Account connected" : "Authorization ended: " + oauth.replaceAll("-", " "));
        params.delete("oauth");
        const clean = location.pathname + (params.toString() ? "?" + params.toString() : "") + location.hash;
        replaceUrl(clean);
      }
    }
  }, [ready, popVersion]);

  useEffect(() => {
    function onCommand(event: KeyboardEvent) {
      if (me.data && (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        if (!document.querySelector("dialog[open]")) setCommand(true);
      }
    }
    window.addEventListener("keydown", onCommand);
    return () => window.removeEventListener("keydown", onCommand);
  }, [me.data]);
  useEffect(() => {
    if (!notice) return;
    const timer = setTimeout(() => setNotice(""), 6000);
    return () => clearTimeout(timer);
  }, [notice]);

  function navigate(v: View, project?: string, query?: string, anchor?: string, threadSelection?: string) {
    const params = new URLSearchParams();
    if (v !== "home") params.set("view", v === "connections" ? "settings" : v);
    if (project) params.set("project", project);
    let threadDraft: string | undefined;
    if (v === "threads") {
      const choice = threadSelection ?? (query || project ? newDraft() : "");
      setThread(choice);
      setDraftProject(project);
      if (choice.startsWith("draft-")) threadDraft = choice;
      if (choice) params.set("thread", threadDraft ? "new" : choice);
    }
    if (v === "home") setHomeDraft(newDraft());
    if (v === "memory" && project) params.set("panel", "overview");
    if (v === "memory" && anchor === "all-projects") params.set("panel", "projects");
    const hash = anchor ? "#" + anchor : v === "connections" ? "#connections" : v === "memory" && project ? "#project-memory" : "";
    const url = "/" + (params.size ? "?" + params : "") + hash;
    if (url !== window.location.pathname + window.location.search + window.location.hash || threadDraft !== window.history.state?.threadDraft) {
      pushUrl(url, threadDraft ? { threadDraft } : {});
    }
    setMemoryQuery(query ?? "");
    setTask("");
    setRun("");
    setDraft(undefined);
    setNewTask(null);
    setWorkflowTask("");
    select(undefined);
    setBriefingPlan(undefined);
    setPlanner(false);
    setMobileNav(false);
    setCommand(false);
    window.scrollTo(0, 0);
  }
  useEffect(() => {
    if (view === "home" && focusApprovals) {
      document.getElementById("review-inbox")?.focus();
      setFocusApprovals(false);
    }
  }, [view, focusApprovals]);
  function askNoticed(question: string, projectName: string) {
    const matches = projects.data?.filter((item) => item.name.toLowerCase() === projectName?.toLowerCase());
    navigate("threads", matches?.length === 1 ? matches[0].id : undefined, question);
  }
  function openApprovals() {
    navigate("home");
    setFocusApprovals(true);
  }
  function reviewWorkflow(id: string) {
    setTask("");
    select({ kind: "workflow", id });
  }
  function openAgentsTab(tab: "runs" | "automations" | "history") {
    const url = tab === "runs" ? "/?view=agent" : "/?view=agent&tab=" + tab;
    if (url !== window.location.pathname + window.location.search) pushUrl(url, {});
    window.scrollTo(0, 0);
  }
  function openAgentAction(action: NonNullable<typeof selection>) {
    const params = new URLSearchParams(location.search);
    params.set("view", "agent");
    params.set("action", action.id);
    params.set("kind", action.kind);
    pushUrl("/?" + params, {});
    window.scrollTo(0, 0);
  }
  function prepare(plan?: BriefingPlan, taskID = "") {
    setTask("");
    setWorkflowTask(taskID);
    setBriefingPlan(plan);
    setPlanner(true);
  }
  async function demo() {
    try {
      await api("demo", "POST", {});
      await invalidateDemo(client);
      setNotice("Demo workspace loaded");
    } catch (e) {
      setNotice(errorText(e));
    }
  }
  async function logout() {
    try {
      await api("me/logout", "POST", {});
      client.clear();
      window.location.assign("/");
    } catch (e) {
      setNotice(errorText(e));
    }
  }
  if (me.isPending)
    return (
      <div className="splash">
        <Brand />
        <p>Opening your workspace…</p>
      </div>
    );
  if (!me.data) {
    if (me.error instanceof ApiError && me.error.status === 401) return <Auth done={() => client.invalidateQueries({ queryKey: qk.me })} />;
    return (
      <div className="splash">
        <Brand />
        <p role="alert">{errorText(me.error)}</p>
        <Button onClick={() => me.refetch()}>Retry</Button>
      </div>
    );
  }
  const renderRun = (id: string, chat = false, standalone = false) => (
    <RunReview
      key={id}
      id={id}
      chat={chat}
      standalone={standalone}
      publish={() => {
        select(undefined);
        setDraft({ tool: "github.comment", parentRun: id });
        setRun("");
      }}
      applyPatch={() => {
        select(undefined);
        setDraft({ tool: "coding.apply", parentRun: id });
        setRun("");
      }}
    />
  );
  const renderReview = (value: NonNullable<typeof selection>, standalone = false) =>
    value.kind === "run" ? (
      renderRun(value.id, false, standalone)
    ) : (
      <PersonalActions
        key={value.id}
        initialWorkflow={value.id}
        standalone={standalone}
        onPrepared={(id) => (standalone ? openAgentAction({ kind: "workflow", id }) : select({ kind: "workflow", id }))}
        openConnections={() => navigate("connections")}
        openTask={(id) => {
          select(undefined);
          setTask(id);
        }}
      />
    );
  const conversation = view === "home" || view === "threads";
  const projectId = memoryParams.project || null;
  const agentTab = routeParams.get("tab") === "history" ? "history" : routeParams.get("tab") === "automations" ? "automations" : "runs";
  const actionId = routeParams.get("action");
  const actionKind = routeParams.get("kind");
  const agentAction: typeof selection =
    actionId && /^[a-z\d-]+$/i.test(actionId) && (actionKind === "run" || actionKind === "workflow") ? { id: actionId, kind: actionKind } : undefined;
  const account = me.data.email.split("@")[0];
  const sidebarLinks = (
    <>
      <nav className="nav-section" aria-label="Main navigation">
        {nav.map((n) => {
          const active = view === n.key || (n.key === "agent" && ["loops", "coding"].includes(view));
          return (
            <button key={n.key} className={active ? "nav active" : "nav"} aria-current={active ? "page" : undefined} aria-label={n.name} onClick={() => navigate(n.key)}>
              <n.icon size={16} />
              <span>{n.name}</span>
              {n.key === "agent" && !!summary.data?.approval && (
                <span className="nav-count" aria-label={summary.data.approval + " awaiting approval"}>
                  {summary.data.approval}
                </span>
              )}
            </button>
          );
        })}
      </nav>
      {!!projects.data?.length && (
        <nav className="sidebar-projects" aria-label="Projects">
          <p className="eyebrow">Projects</p>
          {projects.data.slice(0, 5).map((project) => (
            <button
              key={project.id}
              className="nav"
              aria-current={view === "memory" && projectId === project.id ? "page" : undefined}
              onClick={() => navigate("memory", project.id)}
            >
              <span className="project-dot" />
              <span>{project.name}</span>
            </button>
          ))}
          {projects.data.length > 5 && (
            <button className="nav" onClick={() => navigate("memory", undefined, undefined, "all-projects")}>
              All projects
            </button>
          )}
        </nav>
      )}
      <div className="sidebar-bottom">
        <button className={"nav" + (view === "settings" ? " active" : "")} aria-current={view === "settings" ? "page" : undefined} onClick={() => navigate("settings")}>
          <Settings2 size={16} />
          <span>Settings</span>
        </button>
        <button className="profile" aria-label="Account settings" onClick={() => navigate("settings")}>
          <b>{account.charAt(0).toUpperCase()}</b>
          <span>
            <strong>{account}</strong>
            <small className="workspace-status">
              <i aria-hidden="true" data-offline={offline} />
              {offline
                ? "Offline"
                : summary.data?.demo
                  ? "Demo · Sample data"
                  : connected
                    ? "Local · " + connected.length + (connected.length === 1 ? " source" : " sources")
                    : "Local"}
            </small>
          </span>
        </button>
      </div>
    </>
  );
  return (
    <div className="shell">
      <a className="skip-link" href="#main-content">
        Skip to content
      </a>
      <aside className="sidebar">
        <Brand />
        <button className="command-trigger" onClick={() => setCommand(true)}>
          <Search size={15} />
          <span>Search or jump to…</span>
          <kbd>⌘K</kbd>
        </button>
        {sidebarLinks}
      </aside>
      <header className="mobile-bar">
        {view === "home" ? (
          <Brand />
        ) : (
          <button
            className="mobile-back"
            onClick={() => navigate(agentAction ? "agent" : view === "memory" && projectId ? "memory" : "home")}
          >
            ← {agentAction ? "Agents" : view === "memory" && projectId ? "Memory" : "Home"}
          </button>
        )}
        {view === "threads" && <h1 className="mobile-thread-title">Threads</h1>}
        <div className="inline">
          <Button className="icon" variant="ghost" aria-label="Search or jump to" onClick={() => setCommand(true)}>
            <Search size={19} />
          </Button>
          <Button className="icon" variant="ghost" aria-label="Open navigation" aria-haspopup="dialog" onClick={() => setMobileNav(true)}>
            <Menu size={20} />
          </Button>
        </div>
      </header>
      <div className="main-area">
        {offline && (
          <p className="offline-notice" role="status">
            Offline · New requests and live updates are unavailable.
          </p>
        )}
        <main
          id="main-content"
          tabIndex={-1}
          className={
            "content" +
            (conversation
              ? " assistant-home"
              : view === "agent"
                ? " agents-page"
                : view === "prepare"
                  ? " prepare-page"
                  : view === "settings"
                    ? " settings-page"
                    : "")
          }
        >
          {!conversation && view !== "settings" && !(view === "memory" && projectId) && !(view === "agent" && agentAction) && (
            <div className="heading">
              <div>
                {summary.data?.demo && (
                  <span className="pill demo-pill">
                    <span /> Demo workspace
                  </span>
                )}
                <h1>{labels[view].title}</h1>
                {labels[view].description && <p>{labels[view].description}</p>}
              </div>
              {view === "loops" && (
                <Button onClick={() => setNewTask("")}>
                  <Plus size={17} /> New task
                </Button>
              )}
              {view === "coding" && (
                <div className="inline">
                  <Button variant="outline" onClick={() => prepare()}>
                    Plan coding workflow
                  </Button>
                  <Button onClick={() => setDraft({ tool: "coding.run" })}>
                    <Plus size={17} /> New coding run
                  </Button>
                </div>
              )}
            </div>
          )}
          {conversation && (
            <Assistant
              initialQuestion={view === "threads" ? memoryQuery : ""}
              projectScope={view === "threads" && !threadId ? draftProject : undefined}
              thread={view === "threads"}
              offline={offline}
              threadId={threadId}
              threadKey={conversationKey}
              activeThread={currentThread}
              threadList={threads.data ?? []}
              threadListError={threads.error?.message}
              onSelectThread={(id) => navigate("threads", undefined, undefined, undefined, id)}
              onNewThread={() => navigate("threads", undefined, undefined, undefined, newDraft())}
              onStartHome={() => navigate("threads", undefined, undefined, undefined, homeDraft)}
              onSavedThread={savedThread}
              onRenameThread={renameThread}
              onDeleteThread={deleteThread}
              draftProjectName={projects.data?.find((item) => item.id === draftProject)?.name}
              historyPending={view === "threads" && (threads.isPending || (!!threadId && savedTurns.isPending))}
              historyError={savedTurns.error ? errorText(savedTurns.error) : undefined}
              retryHistory={() => void savedTurns.refetch()}
              turns={turns}
              setTurns={setTurns}
              onClear={clearTurns}
              openApprovals={openApprovals}
              openTask={setTask}
              navigate={navigate}
              renderRun={(id) => renderRun(id, true)}
            >
              <div className="home-briefing">
                <HomeGreeting
                  account={account}
                  data={briefing.data}
                  summary={summary.data}
                  providers={activeSources}
                  openPrepare={() => navigate("prepare")}
                  openThread={threads.data?.some((item) => item.turn_count) ? () => navigate("threads") : undefined}
                />
                <ActionInbox
                  openTask={setTask}
                  data={briefing.data}
                  error={briefing.error}
                  prepare={prepare}
                  select={select}
                  askNoticed={askNoticed}
                  reviewWorkflow={reviewWorkflow}
                />
                {summary.data && !summary.data.demo && !summary.data.hasSources && (
                  <section className="stack home-group" aria-label="Set up your workspace">
                    <h2>Add your first source</h2>
                    <p>Connect an account, choose local folders, or import past conversations so Home can use your context.</p>
                    <div>
                      <Button onClick={() => navigate("connections")}>Set up sources</Button>
                    </div>
                    <details>
                      <summary>Try sample data</summary>
                      <Button variant="outline" onClick={demo}>
                        Load demo workspace
                      </Button>
                    </details>
                  </section>
                )}
              </div>
            </Assistant>
          )}
          {view === "prepare" && (
            <>
              {briefing.isPending && (
                <p className="muted" role="status">
                  Loading your briefing…
                </p>
              )}
              {briefing.error && (
                <Button variant="outline" disabled={offline} onClick={() => void briefing.refetch()}>
                  Retry briefing
                </Button>
              )}
              {briefing.data && !briefing.data.enabled && (
                <div className="inline prepare-settings">
                  <p className="muted">Proactive assistance is off.</p>
                  <Button variant="outline" onClick={() => navigate("settings", undefined, undefined, "monitoring")}>
                    Set up assistance
                  </Button>
                </div>
              )}
              {(briefing.data || briefing.error) && (
                <BriefingGroups
                  data={briefing.data}
                  error={briefing.error}
                  openTask={setTask}
                  prepare={prepare}
                  reviewWorkflow={reviewWorkflow}
                  covered={[]}
                  askNoticed={askNoticed}
                />
              )}
            </>
          )}
          {view === "loops" && <Loops open={setTask} />}
          {view === "memory" && (
            <MemoryView
              key={location.search + "|" + memoryQuery}
              initialQuery={memoryQuery}
              notify={setNotice}
              open={setTask}
              ask={(project, question) => navigate("threads", project, question)}
            />
          )}
          {view === "agent" &&
            (agentAction ? (
              <section className="stack agent-run-page" aria-label="Run details">
                <div>
                  <Button variant="ghost" onClick={() => openAgentsTab(agentTab)}>
                    Back to {agentTab === "history" ? "History" : "Runs"}
                  </Button>
                </div>
                {renderReview(agentAction, true)}
              </section>
            ) : (
              <>
                <div className="agent-page-header">
                  <div className="tabs memory-views" role="group" aria-label="Agents views">
                    {(
                      [
                        { id: "runs", label: "Runs" },
                        { id: "automations", label: "Automations" },
                        { id: "history", label: "History" },
                      ] as const
                    ).map((tab) => (
                      <Button
                        key={tab.id}
                        aria-pressed={agentTab === tab.id}
                        variant={agentTab === tab.id ? "outline" : "ghost"}
                        onClick={() => openAgentsTab(tab.id)}
                      >
                        {tab.label}
                      </Button>
                    ))}
                  </div>
                </div>
                {agentTab === "automations" ? (
                  <div className="stack agent-automations">
                    <h2>Background assistance</h2>
                    <div className="project-overview">
                      <ProactiveSettings embedded />
                      <div className="project-aside">
                        <MonitoringSummary data={briefing.data} />
                      </div>
                    </div>
                    <a href="/?view=settings#advanced">Schedules, limits, and feedback</a>
                  </div>
                ) : (
                  <>
                    {agentTab === "runs" && (
                      <form
                        className="prompt-handoff"
                        onSubmit={(event) => {
                          event.preventDefault();
                          const prompt = String(new FormData(event.currentTarget).get("prompt") ?? "").trim();
                          if (prompt) navigate("threads", undefined, prompt);
                        }}
                      >
                        <Input name="prompt" aria-label="Hand off a task" placeholder="Hand off a task…" maxLength={3000} required />
                        <Button type="submit">Continue</Button>
                      </form>
                    )}
                    {agentTab === "runs" && (
                      <div className="agent-destinations">
                        <div className="inline" role="group" aria-label="Prepare work">
                          <Button variant="outline" onClick={() => prepare()}>
                            Plan a workflow
                          </Button>
                          <Button variant="ghost" onClick={() => setDraft({})}>
                            Prepare a single action
                          </Button>
                        </div>
                        <nav className="inline" aria-label="Agent work">
                          <button className="text-link" onClick={() => navigate("loops")}>
                            Commitments
                          </button>
                          <button className="text-link" onClick={() => navigate("coding")}>
                            Coding sessions
                          </button>
                        </nav>
                      </div>
                    )}
                    <ActionInbox openTask={setTask} select={openAgentAction} activity historyOnly={agentTab === "history"} />
                  </>
                )}
              </>
            ))}
          {view === "coding" && <Runs coding open={setRun} openWorkflow={reviewWorkflow} />}
          {view === "connections" && <ConnectionsAndData accountId={me.data.id} demo={demo} notify={setNotice} />}
          {view === "settings" && (
            <SettingsSections
              accountId={me.data.id}
              demonstration={!!summary.data?.demo}
              demo={demo}
              logout={logout}
              notify={setNotice}
              appearance={appearance}
              updateAppearance={updateAppearance}
            />
          )}
        </main>
      </div>
      {mobileNav && (
        <Modal title="Navigation" close={() => setMobileNav(false)}>
          {sidebarLinks}
        </Modal>
      )}
      {command && (
        <Modal title="Search or jump to" minimal close={() => setCommand(false)}>
          <CommandMenu projects={projects.data ?? []} navigate={navigate} newThreadDraft={newDraft} />
        </Modal>
      )}
      {selection && (
        <Modal title="Action details" close={() => select(undefined)}>
          {renderReview(selection)}
        </Modal>
      )}
      {task && (
        <TaskSheet
          id={task}
          close={() => setTask("")}
          notify={setNotice}
          workflow={() => prepare(undefined, task)}
          openWorkflow={reviewWorkflow}
          plan={(tool) => {
            setDraft({ task, tool });
            setTask("");
          }}
        />
      )}
      {planner && (
        <Modal title={view === "coding" ? "Plan coding workflow" : "Plan a workflow"} close={() => setPlanner(false)}>
          <PersonalActions
            key={workflowTask || briefingPlan?.suggestion}
            codingOnly={view === "coding"}
            initialTask={workflowTask}
            briefingPlan={briefingPlan}
            openConnections={() => navigate("connections")}
            openTask={(id) => {
              setPlanner(false);
              setTask(id);
            }}
            onPrepared={(id) => {
              setPlanner(false);
              reviewWorkflow(id);
            }}
          />
        </Modal>
      )}
      {newTask !== null && <TaskEditor initialTitle={newTask} close={() => setNewTask(null)} notify={setNotice} />}
      {draft && (
        <DraftSheet
          {...draft}
          openConnections={() => navigate("connections")}
          close={() => setDraft(undefined)}
          created={(id) => {
            setDraft(undefined);
            if (!conversation) navigate(draft.tool === "coding.run" ? "coding" : "agent");
            setRun(id);
          }}
        />
      )}
      {run && (
        <Modal title="Action details" close={() => setRun("")}>
          {renderRun(run)}
        </Modal>
      )}
      {notice && (
        <div className="toast" role="status">
          {notice}
          <button aria-label="Dismiss notification" onClick={() => setNotice("")}>
            <X size={15} />
          </button>
        </div>
      )}
    </div>
  );
}

function HomeGreeting({
  account,
  data,
  summary,
  providers,
  openPrepare,
  openThread,
}: {
  account: string;
  providers: string[];
  data?: ReturnType<typeof useBriefing>["data"];
  summary?: Summary;
  openPrepare: () => void;
  openThread?: () => void;
}) {
  const { data: settings } = useQuery({ queryKey: qk.settings, queryFn: () => api<Settings>("settings") });
  const now = new Date();
  const timeZone = settings?.timezone;
  const hour = Number(new Intl.DateTimeFormat("en", { timeZone, hour: "numeric", hourCycle: "h23" }).format(now));
  const timestamp = new Intl.DateTimeFormat("en", { timeZone, weekday: "long", month: "long", day: "numeric" }).format(now);
  const greeting = hour < 12 ? "Good morning" : hour < 18 ? "Good afternoon" : "Good evening";
  const name = account.split(/[._+-]/).find(Boolean)?.replace(/^./, (letter) => letter.toUpperCase()) || account;
  const firstFinding = data?.suggestions.find((item) => !item.workflow);
  return (
    <header className="home-intro">
      <p className="eyebrow">
        {timestamp}
        {data?.enabled && !data.unhealthy && <span role="status"> · {data.notify ? "New briefing items" : "Monitoring active"}</span>}
      </p>
      <h1>
        {greeting}, {name}.
      </h1>
      <p>
        {summary?.approval ? summary.approval + (summary.approval === 1 ? " change needs" : " changes need") + " your approval. " : ""}
        {data?.unhealthy ? (
          "Proactive assistance needs attention."
        ) : firstFinding ? (
          <>
            Continuum noticed{" "}
            <button className="text-link" onClick={openPrepare}>
              {firstFinding.title}
            </button>
            .
          </>
        ) : data?.enabled ? (
          "Nothing new has surfaced."
        ) : summary && !summary.demo && !summary.hasSources ? (
          "Add a source to make this briefing yours."
        ) : (
          "Ask about your work, recall a decision, or prepare an action."
        )}
      </p>
      {!!providers.length && (
        <p className="eyebrow source-attribution">From {providers.map((provider) => providerNames[provider] ?? pretty(provider)).join(" · ")}</p>
      )}
      <div className="home-intro-links">
        <Button variant="ghost" onClick={openPrepare}>
          Full briefing <span aria-hidden="true">→</span>
        </Button>
        {openThread && (
          <Button variant="ghost" onClick={openThread}>
            Continue conversation
          </Button>
        )}
        {summary?.demo && (
          <span className="pill demo-pill">
            <span /> Demo workspace
          </span>
        )}
      </div>
    </header>
  );
}

function CommandMenu({
  projects,
  navigate,
  newThreadDraft,
}: {
  projects: { id: string; name: string }[];
  navigate: (view: View, project?: string, query?: string, anchor?: string, threadSelection?: string) => void;
  newThreadDraft: () => string;
}) {
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const search = useRef<HTMLInputElement>(null);
  useEffect(() => {
    search.current?.focus();
  }, []);
  const term = query.trim();
  const matches = (name: string) => name.toLocaleLowerCase().includes(term.toLocaleLowerCase());
  type CommandItem = { name: string; view: View; project?: string; prompt?: string; anchor?: string; threadSelection?: string };
  const goToItems: CommandItem[] = [
    ...nav.map((item) => ({ name: item.name, view: item.key as View })),
    { name: "New thread", view: "threads", threadSelection: "new" },
    { name: "Prepare", view: "prepare" },
    { name: "Commitments", view: "loops" },
    { name: "Coding sessions", view: "coding" },
    { name: "Settings", view: "settings" },
    { name: "Sources", view: "settings", anchor: "connections" },
    { name: "Local files", view: "settings", anchor: "connections" },
    { name: "AI and models", view: "settings", anchor: "models" },
    { name: "Assistance", view: "settings", anchor: "monitoring" },
    { name: "Get started", view: "settings", anchor: "setup" },
  ];
  const groups: { label: string; items: CommandItem[] }[] = [
    { label: "Ask Continuum", items: term ? [{ name: "Ask Continuum: “" + term + "”", view: "threads", prompt: term }] : [] },
    { label: "Go to", items: goToItems.filter((item) => matches(item.name)) },
    {
      label: "Projects",
      items: projects.filter((project) => matches(project.name)).slice(0, 8).map((project) => ({ name: project.name, view: "memory", project: project.id })),
    },
    { label: "Memory", items: term ? [{ name: "Search Memory for “" + term + "”", view: "memory", prompt: term }] : [] },
  ];
  const choices = groups.flatMap((group) => group.items);
  function choose(item: CommandItem | undefined) {
    if (!item) return;
    navigate(item.view, item.project, item.prompt, item.anchor, item.threadSelection === "new" ? newThreadDraft() : item.threadSelection);
  }
  return (
    <form
      className="command-menu"
      onSubmit={(event) => {
        event.preventDefault();
        choose(choices[active]);
      }}
    >
      <div className="command-search">
        <Search size={18} aria-hidden="true" />
        <Input
          role="combobox"
          aria-label="Search commands and projects"
          aria-expanded="true"
          aria-controls="command-options"
          aria-autocomplete="list"
          aria-activedescendant={choices[active] ? "command-option-" + active : undefined}
          placeholder="Ask, search, or jump to…"
          ref={search}
          value={query}
          maxLength={3000}
          onChange={(event) => {
            setQuery(event.target.value);
            setActive(0);
          }}
          onKeyDown={(event) => {
            if (!choices.length || !["ArrowUp", "ArrowDown"].includes(event.key)) return;
            event.preventDefault();
            const next = (active + (event.key === "ArrowDown" ? 1 : -1) + choices.length) % choices.length;
            setActive(next);
            document.getElementById("command-option-" + next)?.scrollIntoView({ block: "nearest" });
          }}
        />
        <kbd>Esc</kbd>
      </div>
      <div id="command-options" className="command-options" role="listbox" aria-label="Commands">
        {groups
          .filter((group) => group.items.length)
          .map((group) => (
            <div key={group.label} role="group" aria-label={group.label}>
              <p className="eyebrow" aria-hidden="true">
                {group.label}
              </p>
              {group.items.map((item) => {
                const index = choices.indexOf(item);
                return (
                  <button
                    className="nav"
                    key={group.label + ":" + (item.project ?? item.anchor ?? item.threadSelection ?? item.view)}
                    type="button"
                    role="option"
                    tabIndex={-1}
                    aria-selected={index === active}
                    id={"command-option-" + index}
                    onClick={() => choose(item)}
                  >
                    {item.project && <span className="project-dot" />}
                    <span>{item.name}</span>
                    <ChevronRight size={14} />
                  </button>
                );
              })}
            </div>
          ))}
      </div>
      <footer>
        <kbd>↑ ↓</kbd> Navigate <kbd>↵</kbd> Open <kbd>Esc</kbd> Close
      </footer>
    </form>
  );
}
