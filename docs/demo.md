# Demo scenarios

Create a local account, then select **Load demo workspace**.

| Scenario | Expected result |
| --- | --- |
| Memory | Ask “What did I decide about my project architecture?” A cited answer mentions Go, PostgreSQL, and pgvector. |
| Commitment | Open the final proposal task. Inspect the original promise and its inferred Thursday deadline. Confirm or dismiss it. |
| GitHub | Open Loops shows one candidate for the assigned issue and one for the requested review. Reloading the demo keeps them deduplicated. |
| Follow-up | Open the design handoff task and prepare an action. Reject the first proposal. Repeat, approve the draft, and inspect the synthetic receipt. The task moves to Waiting. |
| Calendar | Open “Schedule: Plan a Studio Relay discussion.” Prepare an action, inspect the time zone and attendees, approve, and inspect the simulated event receipt. |
| Recovery | Run the mocked Go integration test named TestUncertainWriteRecovery. A send loses its response. Redelivery finds the Sent message without issuing another write. |
| Privacy | In Connections, disconnect Demo and choose Remove imported data. Its sources and derived records disappear. |
| Coding | From the assigned issue, prepare a coding action and choose Codex. Inspect the synthetic patch and test result. Repeat with Claude Code. The review task demonstrates a read-only report. From either result, propose a GitHub comment and approve it separately. |
