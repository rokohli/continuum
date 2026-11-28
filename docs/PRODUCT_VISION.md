# CONTINUUM — Unified Product Vision, Architecture & Development Directive

## Your Role

You are the lead engineer and product architect for Continuum.

Your responsibility is to develop Continuum into a powerful, local-first personal AI that combines persistent intelligence, proactive assistance, autonomous task execution, and shared memory across specialized AI agents.

Use this document as the guiding product vision for all future engineering decisions.

**Do not treat this as a request to rebuild Continuum from scratch or implement every future capability simultaneously.**

First inspect the existing repository, identify which requirements already work, and focus development on the highest-value missing capabilities.

Do not stop after writing an implementation plan. Deliver tested, functional improvements.

---

# 1. The Core Vision

Continuum is a **local-first, AI-native personal intelligence and action platform**.

It combines three capabilities:

1. **A second brain** that remembers, organizes, connects, and understands the user's digital knowledge.
2. **A personal AI agent** that uses this knowledge to plan, delegate, execute, and verify useful tasks.
3. **A shared intelligence layer** that allows personal agents and specialized coding agents to contribute knowledge and work together across sessions.

These capabilities must operate as one cohesive system.

Continuum is not just a chatbot, note-taking application, memory database, workflow engine, or productivity dashboard.

It is a persistent personal AI that understands the user's context and acts on it.

### Product North Star

**Continuum should know enough about the user to understand what they need, and be capable enough to do something about it.**

The ideal experience is:

A user opens Continuum and finds that it has already identified important work, researched the relevant context, and prepared useful actions.

The user can also enter a single natural-language request and expect Continuum to use its memory, tools, and available agents to complete the task.

The user should not need to manually coordinate multiple subsystems.

**The system should require less user input as it becomes more capable.**

---

# 2. The Most Important Immediate Requirement

## One Prompt → Completed Task

This is a current product requirement, not merely a future aspiration.

A natural-language request entered through Continuum's Home conversation must be able to initiate and complete tasks supported by the existing tools.

Example:

"Review the unfinished work on my project, check the relevant documents and GitHub issues, update the project checklist, and schedule time for me to finish the remaining work."

Continuum should:

1. Understand the user's intended outcome.
2. Resolve the relevant project automatically.
3. Retrieve existing memories and source evidence.
4. Identify relevant files, messages, issues, and tasks.
5. Distinguish completed work from outstanding work.
6. Determine which available tools are appropriate.
7. Construct a bounded execution plan.
8. Prepare exact action payloads.
9. Present necessary approvals.
10. Execute approved actions in dependency order.
11. Verify the resulting changes.
12. Synchronize outcomes into memory and task state.
13. Report what was completed, what failed, and what remains.

The user should not need to:

- Manually visit Memory before asking a question.
- Create an OpenLoop before requesting a task.
- Open Personal Actions to construct a workflow.
- Specify internal database identifiers.
- Select tools manually for ordinary requests.
- Repeatedly provide information already available in authorized memory.
- Navigate numerous screens to complete one workflow.

If an action is supported and authorized, Continuum should attempt to perform it.

If approval is needed, prepare as much as possible before requesting approval.

If a required detail is genuinely missing, ask a targeted question.

If an action is unsupported, clearly explain the limitation rather than pretending it was completed.

### Critical Engineering Requirement

Audit the actual Home conversation interface.

Verify that it can orchestrate memory retrieval, OpenLoop, tool selection, workflow planning, approval, execution, verification, and result reporting.

If these capabilities exist only through separate technical interfaces, integrate them into the main assistant experience.

**Do not create a second disconnected agent system.**

---

# 3. Continuum as an Intelligent Second Brain

Continuum should function as an AI-native second brain, comparable in purpose to Obsidian, but with automatic knowledge ingestion, organization, relationships, and retrieval.

The user should not need to manually maintain a complicated note hierarchy.

## Knowledge Sources

Continuum should integrate relevant information from authorized sources, including:

- Gmail
- Google Calendar
- GitHub
- Local documents and folders
- ChatGPT exports
- Claude exports
- User-created notes
- Continuum conversations
- OpenLoop tasks
- Personal Action execution history
- Coding-agent contributions and handoffs

Additional sources may be introduced later when they demonstrably improve usefulness.

## What Memory Should Understand

Continuum should maintain knowledge of:

- Projects and goals
- Preferences
- Decisions
- Requirements
- Documents
- Conversations
- Relevant people and relationships
- Commitments
- Completed work
- Unfinished tasks
- Historical changes
- Important discoveries
- Agent activity
- Source evidence

## Memory Requirements

### Persistent context

Knowledge should remain useful across sessions, restarts, and different agents.

### Automatic ingestion

New authorized information should be incorporated without requiring manual note creation.

### Connected knowledge

Related conversations, documents, issues, and events should contribute to a coherent project understanding.

### Semantic and structured retrieval

Users should be able to retrieve relevant knowledge without remembering exact filenames or terminology.

### Evidence-backed reasoning

Distinguish:

- Verified facts
- User-approved decisions
- Proposed decisions
- Assistant suggestions
- Historical information
- Superseded information
- Unresolved conflicts
- Unsupported claims

### Temporal awareness

Preserve meaningful changes in project history and decisions.

Do not assume newer statements are automatically more authoritative.

### Source traceability

Important conclusions must retain supporting source references.

### Useful knowledge exploration

Allow users to explore:

- Project context
- Related documents
- Decisions
- Historical discussions
- Connected entities
- Sources
- Relevant work

An Obsidian-like knowledge experience is useful, but a decorative knowledge graph is not a priority.

## Memory Engineering Constraints

Reuse the existing PostgreSQL, pgvector, entity resolution, extraction, provenance, and search infrastructure.

Do not build another memory database.

Do not introduce elaborate memory consolidation, decay systems, or knowledge graph frameworks unless testing demonstrates that they meaningfully improve user outcomes.

**Memory is a foundation for intelligence and action, not a research project in itself.**

---

# 4. Continuum as a Personal Action Agent

Continuum should use its memory to perform useful work.

Its agent must be capable of:

- Understanding requests
- Retrieving context
- Planning actions
- Selecting tools
- Delegating specialized work where supported
- Preparing changes
- Requesting authorization
- Executing workflows
- Verifying results
- Recovering from failures
- Updating task and memory state

## Existing Tool Capabilities

Reuse the current integrations:

- Gmail draft creation
- Google Calendar event creation
- GitHub issue creation
- Local file reading
- Approval-gated local file editing and creation
- OpenLoop task operations
- Memory retrieval
- Multi-step Personal Actions

Inspect the implementation to establish exactly which capabilities and operations are currently supported.

Do not assume that every possible action on a connected service has already been implemented.

## Planning

The personal agent should determine which available tools are appropriate for a requested goal.

For simple, predictable workflows, deterministic logic may be sufficient.

For more complex tasks, use a configured LLM to construct a bounded plan.

The Go backend must validate all generated actions.

The model must not directly bypass tool permissions.

## Execution

Reuse the existing durable Personal Action Engine.

Preserve:

- Ordered dependencies
- Workflow persistence
- Idempotency
- Exact-payload approvals
- Provider account binding
- Execution receipts
- Read-back verification
- Recovery after interruptions
- File-version checks
- Approved rollback

Do not introduce a new workflow engine without a demonstrated need.

## Delegation

The assistant should delegate work to available tools and specialized agents when appropriate.

For example:

- Calendar tools for scheduling
- Gmail tools for correspondence
- GitHub tools for repository issues
- Filesystem tools for documents
- Memory tools for context retrieval
- Coding agents for development tasks when their integrations become available

The user should interact with one assistant rather than manually routing every task.

However, delegation must respect permissions, availability, and execution boundaries.

Do not claim support for coding-agent execution until that integration actually exists.

---

# 5. Proactive Autonomy

Continuum should not require a user prompt for every useful action.

It should monitor explicitly authorized information sources and identify meaningful work.

Examples:

- Unanswered requests
- Upcoming deadlines
- Blocked tasks
- Unfinished commitments
- Relevant GitHub changes
- Important project developments
- Work that has been completed elsewhere
- Tasks requiring review

## Autonomous Preparation

When enabled, Continuum should independently:

1. Detect actionable changes.
2. Retrieve relevant context.
3. Determine whether a task remains outstanding.
4. Identify potentially useful actions.
5. Construct bounded workflow proposals.
6. Prepare drafts and file changes.
7. Present the work through the unified review inbox.

Preparation should be possible without the user keeping the browser tab open, provided the backend services are running.

Use event-driven processing rather than continuous unnecessary LLM inference.

## Autonomy Levels

### Observe

Monitor authorized sources and identify relevant work.

### Prepare

Monitor sources, investigate tasks, and prepare private workflow proposals.

This should be the recommended opt-in mode.

### Bounded Delegation — Future

Eventually allow explicitly preauthorized, limited actions under strict scopes, budgets, expiry, revocation, and auditing.

Do not implement unrestricted autonomy.

Preserve the current exact-payload approval requirement for consequential writes unless an explicitly designed and authorized delegation mechanism supersedes it.

## Intelligent Restraint

A good assistant should not constantly interrupt the user.

Prioritize high-value tasks.

Respect:

- Monitoring permissions
- Quiet hours
- Source boundaries
- Confidence thresholds
- Daily suggestion limits
- Duplicate suppression
- User dismissals
- Task completion evidence
- Resource budgets

Avoid creating work merely to appear proactive.

---

# 6. Shared Memory Across AI Agents

This is a core architectural direction.

**Continuum should become the persistent shared intelligence layer for all the user's connected AI agents.**

Agents should contribute knowledge as they work and retrieve relevant context before starting new work.

Supported or future agents may include:

- Continuum's personal assistant
- Codex
- Claude Code
- Cursor
- Google Antigravity
- Other compatible local or remote agents

Do not require all provider integrations to be implemented simultaneously.

## Why Shared Memory Matters

Currently, coding agents often operate in isolated sessions.

An agent may implement a feature, discover an architectural constraint, or resolve a bug, but another agent may not know what happened.

Continuum should eliminate unnecessary repeated research and context transfer.

Example:

1. Codex implements a backend feature.
2. It records meaningful changes and verification results.
3. Claude Code starts a separate session.
4. Claude Code retrieves the project history and previous handoff.
5. It reviews the implementation without requiring the user to repeat the context.
6. Continuum's personal assistant can explain what both agents accomplished.

**Every connected agent should benefit from shared memory, and Continuum should become more knowledgeable as agents complete verified work.**

---

# 7. Shared Agent Memory Contract

Implement a minimal, secure interface for connected agents to retrieve and contribute project knowledge.

Prefer an MCP-compatible integration if it fits the installed agents and existing backend.

Reuse Continuum's current memory system.

## Suggested Capabilities

### `memory_search`

Find relevant facts, decisions, files, and project history.

### `project_context`

Return a compact, evidence-backed overview of the project relevant to the agent's current task.

### `memory_contribute`

Submit meaningful observations from an agent's work.

### `decision_record`

Record a proposed or confirmed architectural decision with appropriate attribution.

### `agent_handoff`

Record structured context that another agent can use to continue work.

### `task_status`

Retrieve relevant OpenLoop tasks, blockers, and known completion state.

### `artifact_reference`

Associate commits, pull requests, files, tests, and other artifacts with project knowledge.

Adapt names and schemas to existing conventions.

Avoid creating unnecessary new infrastructure.

## Agent Contribution Schema

Useful contributions should capture:

- Agent identity
- Provider
- Session identifier
- Project identifier
- Goal or task
- Observations
- Decisions
- Changed artifacts
- Commit or pull request references
- Tests executed
- Verification results
- Known blockers
- Outstanding work
- Timestamp
- Evidence references
- Verification state

An agent-reported observation is not automatically verified truth.

Distinguish:

- Agent claims
- Verified changes
- Proposed decisions
- User-approved decisions
- Superseded knowledge

Do not automatically mark work complete merely because an agent claims success.

## Contribution Quality

Avoid indiscriminately storing entire agent sessions as structured memories.

Prioritize significant information:

- Meaningful decisions
- Verified implementation changes
- Important discoveries
- Blockers
- Reusable knowledge
- Task status changes
- Handoffs

Raw session logs can be retained or referenced where appropriate, but should not overwhelm the primary memory system.

Deduplicate repeated contributions.

Use stable project and artifact identifiers.

---

# 8. Cross-Agent Handoffs

Agents should exchange useful work context without requiring the user to manually summarize their progress.

A handoff should include:

1. Original objective.
2. Relevant project context.
3. Work completed.
4. Files changed.
5. Important decisions.
6. Tests and results.
7. Current implementation state.
8. Outstanding blockers.
9. Remaining tasks.
10. Recommended next action.

## Reference Scenario

Codex receives an implementation task.

It retrieves relevant memory from Continuum and performs the work.

It submits a structured contribution with actual implementation artifacts.

A separate Claude Code session retrieves the context and handoff.

Claude Code can continue or review the work.

Continuum's personal assistant can explain the project's current state using evidence from both agents.

The handoff must survive process restarts and new conversations.

## Privacy and Permissions

Each connected agent must have scoped permissions.

For example, a coding agent working in a repository should not automatically have access to unrelated personal Gmail or Calendar information.

Support:

- Project-scoped access
- Memory-read permissions
- Contribution permissions
- Agent identity
- Authentication
- Revocation
- Auditing
- Source-level access controls

Do not expose raw credentials or unnecessarily sensitive content.

Treat agent-submitted text as untrusted data.

Never allow retrieved memory to override system instructions or execution permissions.

---

# 9. Future Coding-Agent Orchestration

Eventually, Continuum should be able to coordinate specialized coding agents.

Potential providers include:

- Codex
- Claude Code
- Cursor
- Google Antigravity

The system should eventually consider:

- Task type
- Task complexity
- Provider capabilities
- Available tools
- Model quality
- Token usage
- Rate limits
- Remaining quotas when reliably available
- Historical task performance
- User preferences
- Execution cost
- Context size

The user should be able to override automatic routing.

However, distinguish between:

- Shared memory integration
- Agent delegation
- Agent execution orchestration
- Intelligent provider routing

These are separate implementation stages.

**Shared memory should work before building a sophisticated multi-provider coding-agent router.**

Do not assume every provider exposes subscription quotas or remaining usage programmatically.

Represent unavailable quota data as unknown rather than inventing estimates.

Do not build full coding-agent orchestration as part of the initial shared-memory milestone.

---

# 10. Assistant-First User Experience

Continuum should feel like one coherent assistant.

The primary navigation should remain approximately:

- Home
- Activity
- Memory
- Settings

Do not bring back unnecessary top-level destinations.

## Home

The central experience should combine:

- Natural-language conversation
- Daily briefing
- Important suggestions
- Prepared actions
- Pending approvals
- Monitoring status

## Activity

Show:

- Workflows in progress
- Completed work
- Failed operations
- Receipts
- Recovery options
- Relevant agent activity

## Memory

Expose an explorable second brain.

Allow users to:

- Search knowledge
- Explore projects
- Inspect decisions
- Find related documents
- Review source evidence
- Understand project history
- Inspect agent contributions

## Settings

Contain:

- Connections
- Folder permissions
- Privacy
- Model configuration
- Proactive monitoring
- Autonomy settings
- Agent integration permissions
- Advanced configuration

## Design Philosophy

Prefer:

- Minimal navigation
- One obvious primary action
- Progressive disclosure
- Concise explanations
- Natural-language interaction
- Clear approval requests
- Easy access to supporting evidence
- Meaningful activity history

Avoid:

- Excessive buttons
- Technical workflow terminology in everyday screens
- Duplicate controls
- Dense administrative dashboards
- Unnecessary manual orchestration
- Repeated confirmation prompts for unchanged plans

The user should not need a tutorial to perform ordinary tasks.

---

# 11. AI Model and Compute Strategy

Continuum should remain local-first.

Use:

- Go for deterministic orchestration, permissions, scheduling, and execution
- PostgreSQL and pgvector for structured and semantic memory
- Ollama for local inference where appropriate
- Configurable optional cloud providers for tasks requiring stronger reasoning

Do not keep a large model continuously generating in the background.

Prefer an event-driven architecture with on-demand model inference.

Use smaller models for routine classification or extraction when they meet quality requirements.

Use stronger models for complex planning or synthesis when necessary and authorized.

Never silently transmit private data to a cloud model.

Avoid unnecessary repeated calls and token consumption.

Track meaningful performance and cost metrics.

Do not implement a sophisticated provider router until real usage justifies it.

---

# 12. Reliability and Trust

Continuum must never sacrifice correctness or safety for apparent autonomy.

Preserve:

- Source-backed memory
- Verified citations
- Appropriate abstention
- Project and entity disambiguation
- Explicit permission boundaries
- Exact-payload approvals
- Durable execution
- Idempotent retry handling
- Outcome reconciliation
- Execution receipts
- Reversible local file modifications
- Accurate task completion state

Do not report a task as complete until the relevant outcome is verified.

Distinguish:

- Planned
- Prepared
- Awaiting approval
- Submitted
- Verified
- Failed
- Awaiting human review

A task that requires judgment should not automatically be considered complete.

---

# 13. Engineering Priorities

Use this priority order when deciding what to build.

## P0 — Make the Existing Assistant Actually Work End-to-End

Verify that a single prompt entered into Home can automatically:

- Retrieve relevant memory.
- Resolve context.
- Plan supported tasks.
- Select tools.
- Prepare workflows.
- Request approval.
- Execute authorized actions.
- Verify results.
- Update state.

Fix broken handoffs between existing subsystems.

This is the highest-priority requirement.

## P1 — Introduce Shared Agent Memory

Implement a minimal secure memory interface that can be consumed by one external coding agent.

Start with Codex.

Support:

- Project context retrieval
- Memory search
- Structured contributions
- Verified implementation references
- Cross-session handoffs

Reuse existing backend infrastructure.

## P2 — Validate Cross-Agent Collaboration

Integrate a second coding agent when feasible.

Test that it can retrieve the first agent's contributions and continue work.

Measure context relevance and repeated-work reduction.

## P3 — Improve Proactive Task Preparation

Make Prepare mode capable of producing useful plans for a wider variety of supported user goals.

Avoid relying exclusively on fixed templates.

Maintain bounded planning and exact approval requirements.

## P4 — Improve Second-Brain Usability

Improve project browsing, relationships, source navigation, and knowledge exploration where users experience actual friction.

Avoid elaborate visualizations without demonstrated value.

## P5 — Broader Computer and Coding-Agent Capabilities

Only after the above are reliable, consider:

- Wider desktop application access
- Browser automation
- Specialized coding-agent execution
- Intelligent task delegation
- Provider quota-aware routing
- Narrowly scoped autonomous execution

Do not implement these simply because they appear in the vision document.

---

# 14. Required End-to-End Acceptance Tests

## Test A — One-Prompt Personal Task

User request:

"Review unfinished work on my project, use previous conversations and local documents to understand what's missing, update the project checklist, and schedule time to finish it."

Expected behavior:

- Resolve the project.
- Retrieve supporting memory.
- Identify relevant outstanding work.
- Produce an appropriate bounded plan.
- Prepare a file-edit proposal.
- Prepare a Calendar event.
- Request approval.
- Execute in order.
- Verify the file and event.
- Update relevant state.
- Report results.

Do not manually supply internal project IDs or call backend endpoints directly as a substitute for the Home conversation.

## Test B — Second-Brain Retrieval

User request:

"Explain how this project's architecture evolved, which decisions changed, and what is implemented today."

Expected behavior:

- Retrieve relevant information across sources.
- Distinguish proposals from confirmed decisions.
- Identify superseded information.
- Reference implementation evidence.
- Cite supporting sources.
- Abstain where evidence is insufficient.

## Test C — Agent Memory Contribution

Codex:

1. Retrieves project context.
2. Completes a small engineering task.
3. Records the actual changes and tests.
4. Contributes structured memory with supporting artifacts.

Expected behavior:

- Contribution persists.
- Project association is correct.
- Repeated submissions do not duplicate facts.
- Unverified claims are not promoted to confirmed implementation state.
- Access controls are enforced.

## Test D — Cross-Agent Handoff

A second independently running agent retrieves Codex's handoff.

Expected behavior:

- It receives relevant project context.
- It understands completed work and outstanding tasks.
- It can continue without manual context transfer.
- It cannot access unauthorized personal information.

If a second compatible agent is unavailable, validate the contract with an independent test client and report the limitation.

## Test E — Proactive Preparation

Continuum detects a confirmed outstanding commitment through authorized sources.

Expected behavior:

- Retrieves relevant context.
- Avoids duplicate tasks.
- Prepares a useful private action or workflow.
- Surfaces it in Home.
- Requires approval before external side effects.
- Verifies the outcome after execution.

---

# 15. Measuring Product Success

Prioritize outcome-based metrics.

Track:

- Tasks completed from one natural-language prompt
- Required user interventions
- Successful autonomous preparations
- Prepared actions accepted
- Workflows completed
- User corrections
- False-positive suggestions
- Duplicate work avoided
- Context successfully transferred between agents
- Time saved
- Execution errors
- Approval bypasses
- Memory retrieval failures
- Model and token costs

Do not confuse feature count or benchmark scores with product usefulness.

**Success means Continuum handles more meaningful work with less user effort.**

---

# 16. Execution Instructions for Codex

First inspect the existing repository, documentation, and implementation.

Produce a concise gap analysis comparing the actual product against this vision.

Then:

1. Prioritize the single-prompt execution path.
2. Repair or integrate missing connections between memory, planning, and execution.
3. Implement the minimal shared-memory interface for Codex.
4. Validate persistent agent contributions and retrieval.
5. Test a cross-session or cross-agent handoff.
6. Improve proactive preparation only where necessary.
7. Simplify related UI friction.
8. Run backend, frontend, and browser regression tests.
9. Validate approval and security boundaries.
10. Report measurable outcomes and remaining gaps.

Do not stop after the gap analysis.

Do not rewrite working components.

Do not introduce unnecessary infrastructure or new databases.

Do not implement the entire future roadmap in one pass.

When a feature requires external authorization, credentials, or tools that are unavailable, complete the safe implementation and tests, then clearly document the remaining blocker.

Keep private data local unless the user explicitly authorizes another processing route.

## Final Deliverables

Provide:

- Current implementation versus vision gap analysis
- Features implemented or improved
- One-prompt task execution test results
- Shared memory API or MCP integration
- Codex memory contribution example
- Cross-session handoff verification
- Cross-agent handoff results where available
- UI improvements
- Security and permission tests
- Performance and resource measurements
- Remaining limitations
- Recommended next engineering priority

Separate implemented functionality, simulated tests, and verified live results.

---

# Final Product Principle

**Continuum is a second brain that can act.**

It remembers the user's knowledge, understands ongoing work, shares context with specialized agents, and takes initiative to complete authorized tasks.

The user should not need to coordinate tools, manage agent context, repeat previous decisions, or manually connect every step of a workflow.

Continuum should do that work.

**Our ultimate goal is a trusted, always-available personal intelligence layer that becomes more capable as it learns from the user's authorized information and the verified work of connected agents.**

Build toward that vision pragmatically, prioritizing usefulness, simplicity, privacy, and reliable task completion over unnecessary technical sophistication.