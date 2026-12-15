import assert from "node:assert/strict";
import test from "node:test";
import { codingMilestone } from "./milestones.mjs";

test("coding milestones use bounded, predefined phase labels", () => {
  const cases = {
    routing:"Choosing an approved agent",sandbox:"Preparing isolated workspace",
    provider_started:"Running Claude Code",usage:"Running Claude Code",
    diff_ready:"Collecting changes and report",report_ready:"Report ready",
  };
  for (const [stage,phase] of Object.entries(cases)) {
    const event = codingMilestone(stage,"claude");
    assert.equal(event.phase,phase);
    assert.ok(event.summary.length>0);
    assert.ok(Buffer.byteLength(JSON.stringify(event))<300);
  }
});

test("provider-controlled names and output are excluded", () => {
  const privateText = "private prompt and API key ".repeat(500);
  assert.equal(codingMilestone(privateText,"codex"),undefined);
  for (const stage of ["tool","command","file_change","error","usage"]) {
    assert.doesNotMatch(JSON.stringify(codingMilestone(stage,privateText)),/private prompt|API key/);
  }
});
