// Dependency-free self-tests for the factory's pure logic (no LLM calls).
// Run: node selftest.mjs
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { extractEnvelope } from "./lib/prompts.mjs";
import { validateEnvelope } from "./lib/bus.mjs";
import { parseSpec, slugify } from "./lib/spec.mjs";
import { Registry } from "./lib/registry.mjs";

let passed = 0;
function test(name, fn) {
  try {
    fn();
    passed++;
    console.log(`ok - ${name}`);
  } catch (err) {
    console.error(`FAIL - ${name}\n     ${err.message}`);
    process.exitCode = 1;
  }
}

// ---- extractEnvelope -------------------------------------------------------
test("extracts plain JSON", () => {
  const env = extractEnvelope('{"type":"handoff","body":{"summary":"x"}}');
  assert.equal(env.type, "handoff");
});
test("extracts fenced JSON with prose around it", () => {
  const text = 'Here you go:\n```json\n{"type":"verdict","body":{"verdict":"APPROVE"}}\n```\nHope that helps!';
  assert.equal(extractEnvelope(text).body.verdict, "APPROVE");
});
test("extracts JSON followed by trailing prose (greedy outermost scan)", () => {
  const env = extractEnvelope('{"type":"brief","body":{"goal":"g"}} extra words } more');
  assert.equal(env.type, "brief");
});
test("returns null when no envelope", () => {
  assert.equal(extractEnvelope("I done did the thing. DONE"), null);
  assert.equal(extractEnvelope(""), null);
  assert.equal(extractEnvelope(null), null);
});
test("prefers a fenced envelope over stray braces", () => {
  const text = '{not json} ```json\n{"type":"status","body":{}}\n```';
  assert.equal(extractEnvelope(text).type, "status");
});

// ---- validateEnvelope ------------------------------------------------------
const home = mkdtempSync(join(tmpdir(), "factory-selftest-"));
const registry = new Registry(home);
registry.upsertWp({ id: "WP-001", title: "t", phase: "implementing" });
registry.upsertAgent({ sessionId: "wp-WP-001-implementor", role: "implementor", wp: "WP-001" });
registry.upsertAgent({ sessionId: "coordinator", role: "coordinator" });
registry.upsertAgent({ sessionId: "wp-WP-001-reviewer", role: "reviewer", wp: "WP-001" });

test("valid handoff passes", () => {
  const r = validateEnvelope({ from: "wp-WP-001-implementor", to: "reviewer", type: "handoff", wp: "WP-001", body: {} }, registry);
  assert.ok(r.ok, r.errors.join("; "));
});
test("handoff without known wp fails", () => {
  const r = validateEnvelope({ from: "wp-WP-001-implementor", to: "reviewer", type: "handoff", wp: "WP-999", body: {} }, registry);
  assert.ok(!r.ok && r.errors.some((e) => e.includes("known 'wp'")));
});
test("implementor cannot send verdicts", () => {
  const r = validateEnvelope({ from: "wp-WP-001-implementor", to: "supervisor", type: "verdict", wp: "WP-001", body: { verdict: "APPROVE" } }, registry);
  assert.ok(!r.ok && r.errors.some((e) => e.includes("may not send type")));
});
test("only coordinator sends directives", () => {
  const r1 = validateEnvelope({ from: "wp-WP-001-reviewer", to: "supervisor", type: "directive", body: { op: "dispatch", wp: "WP-001" } }, registry);
  assert.ok(!r1.ok);
  const r2 = validateEnvelope({ from: "coordinator", to: "supervisor", type: "directive", body: { op: "dispatch", wp: "WP-001" } }, registry);
  assert.ok(r2.ok, r2.errors.join("; "));
});
test("unknown target rejected", () => {
  const r = validateEnvelope({ from: "coordinator", to: "wizard", type: "directive", body: { op: "status" } }, registry);
  assert.ok(!r.ok);
});
test("bad verdict value rejected", () => {
  const r = validateEnvelope({ from: "wp-WP-001-reviewer", to: "supervisor", type: "verdict", wp: "WP-001", body: { verdict: "MAYBE" } }, registry);
  assert.ok(!r.ok);
});
test("side-channel note allowed for any role", () => {
  const r = validateEnvelope({ from: "coordinator", to: "supervisor", type: "note", body: {} }, registry);
  assert.ok(r.ok, r.errors.join("; "));
});
test("acceptance result enum enforced", () => {
  const bad = validateEnvelope({ from: "x-acceptance", to: "supervisor", type: "acceptance", wp: "WP-001", body: { result: "ok" } }, registry);
  assert.ok(!bad.ok);
});

// ---- spec parsing ----------------------------------------------------------
test("parses tasks.md checkboxes into WPs with context", () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-spec-"));
  writeFileSync(
    join(dir, "tasks.md"),
    `# Feature X\n\n## Phase one\n\n- [x] T001 Already done thing\n- [ ] T002 First open task\n- [ ] Another task without number\n`
  );
  const parsed = parseSpec(dir);
  assert.equal(parsed.wps.length, 3);
  assert.equal(parsed.wps[0].done, true);
  assert.equal(parsed.wps[1].id, "WP-002");
  assert.equal(parsed.wps[1].title, "First open task");
  assert.match(parsed.wps[1].context, /Phase one/);
  assert.equal(parsed.wps[2].title, "Another task without number");
  rmSync(dir, { recursive: true, force: true });
});

test("slugify is stable and safe", () => {
  assert.equal(slugify("Hello, World! — Again"), "hello-world-again");
  assert.equal(slugify("///"), "wp");
});

// ---- registry persistence ----------------------------------------------------
test("registry persists and reloads", () => {
  const reg2 = new Registry(home);
  assert.equal(reg2.wp("WP-001").title, "t");
  assert.ok(reg2.currentImplementor("WP-001"));
  reg2.setPhase("WP-001", "accepted");
  assert.equal(new Registry(home).wp("WP-001").phase, "accepted");
  rmSync(home, { recursive: true, force: true });
});

console.log(process.exitCode ? "\nSELFTEST: FAILURES" : `\nSELFTEST: ${passed} passed`);
process.exit(process.exitCode ?? 0);