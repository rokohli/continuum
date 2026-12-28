"use client";

import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Input } from "../../components/ui";
import { api, date, pretty } from "../api";
import { Pages, Problem } from "../components/shared";
import { qk } from "../query-keys";

export type GraphNode = { id: string; name: string; kind?: string };

const relatedEntityTypes = { "": "All entity types", person: "People", project: "Projects", repository: "Repositories" };
const relatedSourceLinks: Record<string, string> = {
  "": "All source links",
  confirmed: "Confirmed association",
  references: "Source reference",
  import: "Extracted association",
  agent_reported: "Agent report",
};

type RelatedPage = {
  related: (GraphNode & {
    relationship: string;
    source: string;
    source_title: string;
    occurred_at?: string;
    evidence_confidence?: number;
    evidence_conflict?: boolean;
  })[];
  has_more: boolean;
};

export function RelatedEntities({ project, ask }: { project: GraphNode; ask?: (project: string, question: string) => void }) {
  const [options, setOptions] = useState(false),
    [page, setPage] = useState(0),
    [list, setList] = useState(false);
  const [kind, setKind] = useState(""),
    [relationship, setRelationship] = useState(""),
    [name, setName] = useState("");
  const [trail, setTrail] = useState([project]);
  const heading = useRef<HTMLHeadingElement>(null);
  const [selected, setSelected] = useState("");
  const node = trail[trail.length - 1];
  const root = node.id === project.id;
  const relations = useQuery({
    queryKey: [...qk.relatedEntities, node.id, page, kind, relationship, name],
    queryFn: () =>
      api<RelatedPage>(
        "entities/" +
          node.id +
          "/related?" +
          new URLSearchParams({
            offset: String(page * 12),
            entity_kind: kind,
            relationship,
            entity_query: name,
          }),
      ),
  });
  function explore(next: GraphNode) {
    const existing = trail.findIndex((item) => item.id === next.id);
    setTrail(existing < 0 ? [...trail, next] : trail.slice(0, existing + 1));
    setKind("");
    setRelationship("");
    setName("");
    setPage(0);
    heading.current?.focus({ preventScroll: true });
    setSelected("");
  }
  const items = relations.data?.related ?? [];
  const focused = items.find((item) => item.id === selected);
  const nodes = items.map((item, index) => {
    const angle = (index / items.length) * 2 * Math.PI - (items.length > 2 ? Math.PI / 2 : 0);
    return { item, x: 50 + 36 * Math.cos(angle), y: 50 + 37 * Math.sin(angle) };
  });
  return (
    <div className="stack">
      {trail.length > 1 && (
        <div className="inline" aria-label="Relationship path">
          {trail.slice(0, -1).map((item) => (
            <Button key={item.id} variant="ghost" onClick={() => explore(item)}>
              Back to {item.name}
            </Button>
          ))}
        </div>
      )}
      <div>
        <Button variant="ghost" aria-expanded={options} onClick={() => setOptions(!options)}>
          Graph filters
        </Button>
      </div>
      {options && (
        <div className="stack">
          <form
            className="inline"
            onSubmit={(event) => {
              event.preventDefault();
              setName(String(new FormData(event.currentTarget).get("entity") ?? "").trim());
              setPage(0);
            }}
          >
            <label className="field">
              Entity name
              <Input key={node.id} name="entity" defaultValue={name} maxLength={60} />
            </label>
            <Button variant="outline" type="submit">
              Search entities
            </Button>
          </form>
          <div className="inline">
            <label className="field">
              Entity type
              <select
                value={kind}
                onChange={(event) => {
                  setKind(event.target.value);
                  setPage(0);
                }}
              >
                {Object.entries(relatedEntityTypes).map(([value, label]) => (
                  <option key={value} value={value}>
                    {label}
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Source link
              <select
                value={relationship}
                onChange={(event) => {
                  setRelationship(event.target.value);
                  setPage(0);
                }}
              >
                {Object.entries(relatedSourceLinks).map(([value, label]) => (
                  <option key={value} value={value}>
                    {label}
                  </option>
                ))}
              </select>
            </label>
          </div>
        </div>
      )}
      <div
        className="project-overview entity-workspace"
        role="group"
        aria-label={root ? "Project entities that share evidence" : "Entities that share evidence with " + node.name}
      >
        <div className="stack">
          <div className="memory-project-heading">
            <h3 ref={heading} tabIndex={-1}>
              {node.name}
            </h3>
            <Button variant="ghost" aria-pressed={list} onClick={() => setList(!list)}>
              {list ? "Graph view" : "List view"}
            </Button>
          </div>
          <Problem error={relations.error} />
          {relations.isPending ? (
            <p role="status">Loading related entities…</p>
          ) : items.length ? (
            list ? (
              <ul className="memory-items">
                {items.map((item) => (
                  <li key={item.id}>
                    <button className="memory-item" aria-pressed={item.id === selected} onClick={() => setSelected(item.id)}>
                      {item.name}
                      <small>{pretty(item.kind ?? "Related entity")}</small>
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <div className="entity-canvas">
                <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
                  {nodes.map(({ item, x, y }) => (
                    <line key={item.id} x1="50" y1="50" x2={x} y2={y} vectorEffect="non-scaling-stroke" />
                  ))}
                </svg>
                <div className="entity-node entity-root" data-kind={node.kind ?? "project"}>
                  <i aria-hidden="true" />
                  <span>{node.name}</span>
                </div>
                {nodes.map(({ item, x, y }) => (
                  <button
                    key={item.id}
                    type="button"
                    className="entity-node"
                    data-kind={item.kind}
                    style={{ left: x + "%", top: y + "%" }}
                    aria-label={"Explore " + item.name}
                    aria-pressed={item.id === selected}
                    onClick={() => setSelected(item.id)}
                    title={item.name}
                  >
                    <i aria-hidden="true" />
                    <span>{item.name}</span>
                  </button>
                ))}
              </div>
            )
          ) : (
            relations.data && <p className="muted">No related entities match these filters.</p>
          )}
        </div>
        <aside className="project-aside stack" aria-label="Entity Inspector">
          <h3>{focused?.name ?? node.name}</h3>
          <p className="eyebrow">{pretty(focused?.kind ?? node.kind ?? "project")}</p>
          {focused ? (
            <>
              <h4>Connected to {node.name}</h4>
              <p>{relatedSourceLinks[focused.relationship] ?? pretty(focused.relationship)}</p>
              <a href={"/?view=memory&source=" + focused.source}>{focused.source_title}</a>
              {focused.occurred_at && <small>{date(focused.occurred_at, true)}</small>}
              {typeof focused.evidence_confidence === "number" && <p>Evidence confidence {Math.round(focused.evidence_confidence * 100)}%</p>}
              {focused.evidence_conflict && <p className="warning-text">Decision conflict in source</p>}
              <div>
                <Button variant="outline" onClick={() => explore(focused)}>
                  Explore connections
                </Button>
              </div>
            </>
          ) : (
            <p className="muted">{items.length} related entities on this page</p>
          )}
          {(!focused || ["project", "repository"].includes(focused.kind ?? "")) && (
            <a href={"/?view=memory&project=" + (focused?.id ?? node.id) + "&panel=overview#project-memory"}>Open project</a>
          )}
          {ask && (
            <Button variant="ghost" onClick={() => ask(project.id, "What should I know about " + (focused?.name ?? node.name) + "?")}>
              Ask about this
            </Button>
          )}
        </aside>
      </div>
      {(page > 0 || relations.data?.has_more) && <Pages page={page} size={1} count={relations.data?.has_more ? 1 : 0} setPage={setPage} />}
    </div>
  );
}
