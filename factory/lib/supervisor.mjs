// The supervisor: deterministic orchestration core of the software factory.
// Owns agent processes (pi RPC children), per-WP pipelines, the message bus,
// budgets, and the coordinator interaction. LLM judgment lives in the agents;
// every policy here (routing, rounds, strikes, budgets) is enforced in code.
import { mkdirSync, writeFileSync, readFileSync, existsSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { PiRpcAgent, RpcError } from "./rpc-agent.mjs";
import { Registry } from "./registry.mjs";
import { Bus, validateEnvelope } from "./bus.mjs";
import { parseSpec } from "./spec.mjs";
import { systemPromptFor, formatInbound, extractEnvelope } from "./prompts.mjs";
import { ensureWorktree, removeWorktree, detectBaseBranch, git, wpDiffStat } from "./worktrees.mjs";

// Model used when neither --model nor FACTORY_MODEL is set. Override per role
// with FACTORY_MODEL_<ROLE>, factory-wide with FACTORY_MODEL/--model.
export const DEFAULT_MODEL = process.env.FACTORY_DEFAULT_MODEL ?? "qwen/qwen4-35b-a3b";

const TERMINAL_PHASES = ["accepted", "aborted", "failed"];
const ROLES = ["coordinator", "planner", "implementor", "reviewer", "acceptance"];
const DEFAULT_TOOLS = {
  coordinator: "read,grep,find,ls,send_message,read_inbox",
  planner: "read,grep,find,ls,send_message,read_inbox",
  reviewer: "read,grep,find,ls,bash,send_message,read_inbox",
  acceptance: "read,grep,find,ls,bash,send_message,read_inbox",
  implementor: undefined, // full default toolset + bus tools
};

class StageFailure extends Error {} // hard failure → WP blocked + incident
class StagePaused extends Error {} // soft stop → awaiting coordinator decision

export class Factory {
  constructor(opts) {
    this.repo = opts.repo;
    this.home = opts.home;
    this.model = opts.model ?? process.env.FACTORY_MODEL ?? DEFAULT_MODEL;
    this.verbose = !!opts.verbose;
    this.extPath = opts.extPath;
    this.budgets = {
      stageTimeoutMs: (opts.stageTimeoutMin ?? 20) * 60_000,
      wpBudgetMin: opts.wpBudgetMin ?? 90,
      runTimeoutMin: opts.runTimeoutMin ?? 180,
      maxReviewRounds: opts.maxReviewRounds ?? 3,
      maxImplGenerations: opts.maxImplGenerations ?? 2,
      maxAcceptRounds: opts.maxAcceptRounds ?? 2,
      envelopeRetries: 2,
    };
    this.registry = new Registry(this.home);
    this.bus = new Bus(this.home);
    this.handles = new Map(); // sessionId -> AgentHandle
    this.wpChains = new Map(); // wpId -> Promise (serialization per WP)
    this.activeWps = new Set(); // wpIds with a pipeline actually in flight
    // Bound concurrent pipelines: each in-flight WP keeps 1-4 resident pi agents
    // plus build/test load; unbounded dispatches have OOM-killed the machine.
    this.maxConcurrent = Number(process.env.FACTORY_MAX_CONCURRENT) || 4;
    this.coordinatorChain = Promise.resolve();
    this.stopped = false;
    this.finished = null; // {report} once finish directive or forced
    this.rateLimitWarned = new Set();
    this.baseBranch = detectBaseBranch(this.repo);
    for (const d of ["worktrees", "sessions", "logs", "prompts"]) mkdirSync(join(this.home, d), { recursive: true });
    // Child pi processes (and their bus extension) locate the run home via env.
    process.env.FACTORY_HOME = this.home;
    this._initPrompts();
    this._log(`factory home: ${this.home}`);
    this._log(`repo: ${this.repo} (base branch: ${this.baseBranch})`);
  }

  // ------------------------------------------------------------------ setup
  _initPrompts() {
    for (const role of ROLES) {
      const file = join(this.home, "prompts", `${role}.md`);
      if (!existsSync(file)) writeFileSync(file, systemPromptFor(role));
    }
  }

  _log(msg) {
    const line = `[${new Date().toISOString().slice(11, 19)}] ${msg}`;
    console.log(line);
    try {
      writeFileSync(join(this.home, "logs", "supervisor.log"), line + "\n", { flag: "a" });
    } catch {}
  }

  _toolsFor(role) {
    return process.env[`FACTORY_TOOLS_${role.toUpperCase()}`] ?? DEFAULT_TOOLS[role];
  }

  _modelFor(role) {
    return process.env[`FACTORY_MODEL_${role.toUpperCase()}`] ?? this.model;
  }

  // ------------------------------------------------------------- agent handles
  _ensureHandle({ role, wp = null, rev = 1 }) {
    const sessionId = role === "coordinator" ? "coordinator" : `${wp}-${role}${rev > 1 ? `-r${rev}` : ""}`;
    let handle = this.handles.get(sessionId);
    if (handle && !handle.exited()) return handle;
    const cwd = role === "coordinator" || !wp ? this.repo : this.registry.wp(wp)?.worktree ?? this.repo;
    handle = new AgentHandle(this, { role, wp, sessionId, rev, cwd });
    this.handles.set(sessionId, handle);
    this.registry.upsertAgent({ sessionId, role, wp, rev, state: "spawned" });
    return handle;
  }

  async spawnCoordinator() {
    const handle = this._ensureHandle({ role: "coordinator" });
    await handle.ensureProc();
    return handle;
  }

  // Envelope-driven turn: prompt an agent and keep correcting until a valid
  // envelope of an expected type arrives. Implements the stall ladder:
  // timeout → abort+retry → restart session → escalate.
  async requestEnvelope(handle, prompt, { expect, wp = null, timeoutMs } = {}) {
    const budget = this.budgets;
    let attempts = 0;
    let currentPrompt = prompt;
    while (true) {
      attempts++;
      this._guard(wp);
      this.registry.upsertAgent({ sessionId: handle.sessionId, state: "working" });
      let text = null;
      try {
        await handle.promptAndWait(currentPrompt, { timeoutMs: timeoutMs ?? budget.stageTimeoutMs });
        text = await handle.getLastAssistantTextSafe();
      } catch (err) {
        // Stall/crash ladder.
        this.registry.incident("stage_timeout", { wp, sessionId: handle.sessionId, attempt: attempts, error: String(err.message) });
        this._log(`⚠ ${handle.sessionId}: ${err.message} (attempt ${attempts}) — aborting turn`);
        await handle.abortCurrent();
        if (attempts >= 4) throw new StageFailure(`${handle.sessionId}: repeated stalls/crashes: ${err.message}`);
        if (attempts === 3) {
          this._log(`↻ restarting session ${handle.sessionId} (history preserved)`);
          await handle.restartProc();
        }
        currentPrompt =
          `Your previous turn was interrupted (${err.message}). ` +
          `Resume where you left off. When done, reply with ONLY the required JSON envelope.`;
        continue;
      }
      const env = extractEnvelope(text);
      const problems = [];
      if (!env) problems.push("no JSON envelope found in your reply");
      else {
        env.from = handle.sessionId;
        if (wp && !env.wp) env.wp = wp;
        if (!expect.includes(env.type)) problems.push(`type '${env.type}' not allowed here (expected one of: ${expect.join(", ")})`);
        else {
          const v = validateEnvelope(env, this.registry);
          if (!v.ok) problems.push(...v.errors);
        }
      }
      if (problems.length) {
        if (attempts > budget.envelopeRetries + 1) {
          throw new StageFailure(`${handle.sessionId}: no valid envelope after ${attempts} attempts (last: ${problems.join("; ")})`);
        }
        this._log(`✉ ${handle.sessionId}: envelope rejected (${problems.join("; ")}) — requesting resend`);
        currentPrompt =
          `Your previous reply was not a valid envelope: ${problems.join("; ")}.\n` +
          `Reply again with EXACTLY one JSON envelope of type one of [${expect.join(", ")}] and nothing else.`;
        continue;
      }
      if (env.type === "escalation") return env; // caller decides
      this.registry.upsertAgent({ sessionId: handle.sessionId, state: "idle" });
      return env;
    }
  }

  // Guard checked at every stage boundary: stopped WPs unwind quietly.
  _guard(wpId) {
    if (this.stopped) throw new StagePaused("factory stopping");
    if (!wpId) return;
    const wp = this.registry.wp(wpId);
    if (!wp) throw new StageFailure(`unknown wp ${wpId}`);
    if (["aborted", "failed"].includes(wp.phase)) throw new StagePaused(`wp ${wpId} is ${wp.phase}`);
  }

  enqueueWp(wpId, fn) {
    const prev = this.wpChains.get(wpId) ?? Promise.resolve();
    const next = prev.then(fn, fn).catch((err) => this._onPipelineError(wpId, err));
    this.wpChains.set(wpId, next);
    return next;
  }

  _onPipelineError(wpId, err) {
    if (err instanceof StagePaused) {
      this._log(`⏸ ${wpId}: paused (${err.message})`);
      return;
    }
    this._log(`✖ ${wpId}: pipeline error — ${err.message}`);
    this.registry.setPhase(wpId, "blocked", { error: err.message });
    this.registry.incident("pipeline_error", { wp: wpId, error: err.message });
    this.sendToCoordinator({
      kind: "incident",
      summary: `WP ${wpId} pipeline failed and is now blocked: ${err.message}`,
      ask: "Decide: reassign (fresh implementor), abort_wp, or leave blocked. Reply with a directive.",
    }).catch(() => {});
  }

  // ------------------------------------------------------------- coordinator IO
  /** Fire-and-forget event into the coordinator's decision chain. */
  sendToCoordinator(payload) {
    const msg = this.coordinatorChain.then(async () => {
      const coord = this.handles.get("coordinator");
      if (!coord || this.stopped || this.finished) return;
      const text =
        `[EVENT] ${JSON.stringify(payload, null, 2)}\n\n` +
        `Based on this event, decide the next factory action and reply with EXACTLY one directive envelope ` +
        `(to: "supervisor"). If no action is needed right now, you may reply with {"op":"status"} to get a status report instead.`;
      try {
        const env = await this.requestEnvelope(coord, text, { expect: ["directive"], timeoutMs: 10 * 60_000 });
        // Tolerate weaker models putting `wp` on the envelope instead of inside
        // the directive body; without this they ping-pong on "Unknown WP undefined".
        const directive = { ...(env.body ?? {}) };
        if (!directive.wp && env.wp) directive.wp = env.wp;
        // Do NOT await handleDirective: some directives reply via
        // replyCoordinator(), which enqueues ANOTHER event onto this very
        // chain. Awaiting that here would deadlock the chain (the reply waits
        // for this turn to finish; this turn waits for the reply).
        Promise.resolve(this.handleDirective(directive, payload)).catch((err) =>
          this._log(`✖ directive handling failed: ${err.message}`)
        );
      } catch (err) {
        this._log(`✖ coordinator turn failed: ${err.message}`);
        this.registry.incident("coordinator_failure", { error: err.message });
      }
    });
    this.coordinatorChain = msg.catch(() => {});
    return msg;
  }

  async handleDirective(directive, context = {}) {
    const op = directive?.op;
    this._log(`⇄ coordinator directive: ${JSON.stringify(directive)}`);
    switch (op) {
      case "dispatch": {
        const wpId = directive.wp;
        const wp = this.registry.wp(wpId);
        if (!wp) return this.replyCoordinator(`Unknown WP ${wpId}. Known: ${this.registry.wps().map((w) => w.id).join(", ")}`);
        if (!["pending", "blocked", "failed"].includes(wp.phase)) {
          return this.replyCoordinator(`${wpId} is already in phase '${wp.phase}'. Current status available via {"op":"status"}.`);
        }
        if (this.activeWps.size >= this.maxConcurrent) {
          return this.replyCoordinator(
            `Concurrency limit reached (${this.activeWps.size}/${this.maxConcurrent} WPs in flight). ` +
              `${wpId} stays pending — dispatch it again once a slot frees up.`
          );
        }
        // Memory gate: unbounded parallel go builds/tests have OOM-killed this
        // machine twice. Refuse dispatches while headroom is thin.
        const memAvail = this.memAvailableMb();
        const minAvail = Number(process.env.FACTORY_MIN_AVAIL_MB) || 4096;
        if (memAvail !== null && memAvail < minAvail) {
          return this.replyCoordinator(
            `Machine memory low (${Math.round(memAvail)}MB available, need ${minAvail}MB). ` +
              `${wpId} stays pending — dispatch it again once in-flight WPs finish.`
          );
        }
        this.enqueueWp(wpId, async () => {
          this.activeWps.add(wpId);
          try { await this.runWpPipeline(wpId); } finally { this.activeWps.delete(wpId); }
        });
        return;
      }
      case "reassign": {
        const wpId = directive.wp;
        const wp = this.registry.wp(wpId);
        if (!wp) return this.replyCoordinator(`Unknown WP ${wpId}.`);
        if (!["escalated", "blocked", "failed", "implementing", "reviewing"].includes(wp.phase)) {
          return this.replyCoordinator(`${wpId} is in phase '${wp.phase}'; reassignment only makes sense for escalated/blocked/failed WPs.`);
        }
        // Reassignment keeps the existing brief and worktree; without them
        // (e.g. after a planner-stage failure) the pipeline would crash later.
        if (!wp.brief || !wp.worktree) {
          return this.replyCoordinator(`${wpId} has no brief/worktree yet (it never got past planning); use dispatch instead of reassign.`);
        }
        this.enqueueWp(wpId, async () => {
          this.activeWps.add(wpId);
          try { await this.reassignImplementor(wpId, directive.note ?? ""); } finally { this.activeWps.delete(wpId); }
        });
        return;
      }
      case "abort_wp": {
        const wpId = directive.wp;
        if (!wpId || !this.registry.wp(wpId)) {
          return this.replyCoordinator(`Unknown WP ${wpId}. Valid: ${this.registry.wps().map((w) => w.id).join(", ")}`);
        }
        this.registry.setPhase(wpId, "aborted", { abortReason: directive.reason ?? "" });
        for (const h of this.registry.agentsForWp(wpId)) this.handles.get(h.sessionId)?.abortCurrent().catch(() => {});
        this._log(`⊘ ${wpId} aborted by coordinator: ${directive.reason ?? ""}`);
        return;
      }
      case "status":
        return this.replyCoordinator(this.statusReport());
      case "finish": {
        this.finished = { report: directive.report ?? "(no report provided)", byCoordinator: true };
        this._log("✔ coordinator requested finish");
        return;
      }
      default:
        return this.replyCoordinator(`Unknown directive op '${op}'. Valid: dispatch, reassign, abort_wp, status, finish.`);
    }
  }

  replyCoordinator(text) {
    return this.sendToCoordinator({ kind: "supervisor_response", summary: text });
  }

  statusReport() {
    const lines = this.registry.wps().map((w) => {
      const impl = this.registry.currentImplementor(w.id);
      return `${w.id} [${w.phase ?? "pending"}] ${w.title} (impl gen ${impl?.rev ?? "-"}, review round ${w.reviewRound ?? 0}, accept round ${w.acceptRound ?? 0})`;
    });
    const agents = this.registry.agents().map((a) => `${a.sessionId}: ${a.state ?? "?"} (last activity ${a.lastActivity ?? "-"})`);
    return [`WORK PACKAGES:\n${lines.join("\n")}`, `AGENTS:\n${agents.join("\n")}`].join("\n\n");
  }

  // ------------------------------------------------------------- WP pipeline
  async runWpPipeline(wpId) {
    const wp = this.registry.wp(wpId);
    this._log(`▶ ${wpId}: pipeline start (${wp.title})`);
    this.registry.setPhase(wpId, "planning", { dispatchedAt: new Date().toISOString(), reviewRound: 0, acceptRound: 0 });

    // --- Planner: verify scope, produce the brief -------------------------
    const planner = this._ensureHandle({ role: "planner", wp: wpId });
    await planner.ensureProc();
    const planEnv = await this.requestEnvelope(planner, this.plannerKickoff(wp), { expect: ["brief", "escalation"], wp: wpId });
    if (planEnv.type === "escalation") return this.pauseForCoordinator(wpId, "planner escalation", planEnv.body);
    let brief = planEnv.body;
    const missingFields = (b) =>
      ["goal", "done_criteria"].filter((f) => !b?.[f] || (Array.isArray(b[f]) && b[f].length === 0));
    let gaps = missingFields(brief);
    if (gaps.length) {
      // Weaker models occasionally omit fields; one correction round beats blocking.
      const fix = await this.requestEnvelope(
        planner,
        `Your WorkPackageBrief is missing ${gaps.map((f) => `'${f}'`).join(" and ")}. ` +
          `Resend the COMPLETE brief envelope with every required field filled in.`,
        { expect: ["brief", "escalation"], wp: wpId }
      );
      if (fix.type !== "escalation") brief = fix.body;
      gaps = missingFields(brief);
    }
    if (gaps.length) throw new StageFailure(`planner brief missing '${gaps.join("', '")}' after correction round`);
    this.registry.upsertWp({ id: wpId, brief });

    // --- Worktree ----------------------------------------------------------
    const wt = ensureWorktree({ repo: this.repo, home: this.home, wp });
    this.registry.upsertWp({ id: wpId, worktree: wt.path, branch: wt.branch, baseBranch: this.baseBranch });
    this._log(`${wpId}: worktree ${wt.path} on ${wt.branch}`);

    // --- Implement → review → accept ---------------------------------------
    await this.implementationGeneration(wpId, 1, null);
  }

  plannerKickoff(wp) {
    const specContext = wp.context ? `\nSpec context: ${wp.context}` : "";
    return (
      `Plan work package ${wp.id}: "${wp.title}".${specContext}\n` +
      `Source spec: ${wp.source}\n\n` +
      `Verify this WP is sufficiently specified, ground it in the repository you can read, ` +
      `and reply with the WorkPackageBrief envelope (type "brief").`
    );
  }

  async implementationGeneration(wpId, gen, seedNote) {
    this._guard(wpId);
    const wp = this.registry.wp(wpId);
    this.registry.setPhase(wpId, "implementing", { implGen: gen });
    const implementor = this._ensureHandle({ role: "implementor", wp: wpId, rev: gen });
    await implementor.ensureProc();
    const handoff = await this.collectHandoff(wpId, implementor, gen, seedNote);
    await this.reviewGeneration(wpId, gen, handoff);
  }

  /** Prompt the implementor (with optional feedback) until a handoff arrives. */
  async collectHandoff(wpId, implementor, gen, seedNote) {
    this._guard(wpId);
    const wp = this.registry.wp(wpId);
    const brief = wp.brief ? JSON.stringify(wp.brief, null, 2) : "(no planner brief available — work from the task description and the repository)";
    let prompt;
    if (seedNote) {
      prompt =
        `You are a FRESH implementor (generation ${gen}) taking over ${wpId} after previous attempts failed review.\n` +
        `The worktree already contains prior work — inspect it with git log/diff before changing anything.\n\n` +
        `WorkPackageBrief:\n${brief}\n\nConsolidated reviewer/coordinator feedback to address:\n${seedNote}\n\n` +
        `Implement, test, commit, then reply with the handoff envelope.`;
    } else {
      prompt =
        `Implement work package ${wpId} in this worktree (branch ${wp.branch ?? "current"}).\n\n` +
        `WorkPackageBrief:\n${brief}\n\n` +
        `Follow your persona instructions: implement the briefed scope, run the tests/checks yourself, ` +
        `commit on the current branch, then reply with the handoff envelope.`;
    }
    let lastFeedback = null;
    while (true) {
      this._guard(wpId);
      const env = await this.requestEnvelope(implementor, prompt, { expect: ["handoff", "escalation"], wp: wpId });
      if (env.type === "escalation") return this.pauseForCoordinator(wpId, "implementor escalation", env.body);
      return env.body;
    }
  }

  /** Feedback loop within one implementor generation, bounded by maxReviewRounds. */
  async reviewGeneration(wpId, gen, handoff) {
    for (let round = 1; round <= this.budgets.maxReviewRounds; round++) {
      this._guard(wpId);
      this.registry.upsertWp({ id: wpId, reviewRound: round });
      this.registry.setPhase(wpId, "reviewing");
      const evidence = this.collectEvidence(wpId);
      const reviewer = this._ensureHandle({ role: "reviewer", wp: wpId }); // sticky across rounds
      await reviewer.ensureProc();
      const env = await this.requestEnvelope(reviewer, this.reviewPrompt(wpId, round, handoff, evidence), {
        expect: ["verdict", "escalation"],
        wp: wpId,
      });
      if (env.type === "escalation") return this.pauseForCoordinator(wpId, "reviewer escalation", env.body);
      const verdict = String(env.body.verdict).toUpperCase();
      this._log(`${wpId}: review round ${round}/${this.budgets.maxReviewRounds} → ${verdict}`);
      if (verdict === "APPROVE") {
        await this.acceptancePhase(wpId, gen);
        return;
      }
      const remaining = this.budgets.maxReviewRounds - round;
      if (remaining > 0) {
        // Feedback goes back to the SAME implementor session.
        this.registry.setPhase(wpId, "implementing");
        const implementor = this.registry.currentImplementor(wpId);
        const handle = this.handles.get(implementor.sessionId);
        const fbPrompt =
          `Reviewer REJECTED round ${round} of ${wpId}. Address this feedback, re-run your checks, amend the commit, ` +
          `and reply with an updated handoff envelope:\n\n${env.body.feedback ?? ""}`;
        const next = await this.requestEnvelope(handle, fbPrompt, { expect: ["handoff", "escalation"], wp: wpId });
        if (next.type === "escalation") return this.pauseForCoordinator(wpId, "implementor escalation", next.body);
        handoff = next.body;
        continue;
      }
      // Three strikes: escalate to the coordinator for reassignment.
      this.registry.setPhase(wpId, "escalated", { escalationReason: `reviewer rejected ${round} rounds`, lastFeedback: env.body.feedback });
      this._log(`${wpId}: three-strike escalation → coordinator`);
      return this.pauseForCoordinator(
        wpId,
        "review three-strikes exceeded",
        { reason: `Reviewer could not approve after ${round} rounds.`, suggestion: "Reassign to a fresh implementor with the reviewer feedback, or abort_wp.", feedback: env.body.feedback },
        { automatic: true }
      );
    }
  }

  collectEvidence(wpId) {
    const wp = this.registry.wp(wpId);
    if (!wp.worktree) return "(no worktree recorded)";
    try {
      const log = git(["log", "--oneline", `${this.baseBranch}..HEAD`], wp.worktree) || "(no commits)";
      const { stat, status } = wpDiffStat(this.repo, wp.worktree, this.baseBranch);
      return `Committed changes:\n${log}\n\nDiff stat vs ${this.baseBranch}:\n${stat}\n\nUncommitted:\n${status}`;
    } catch (err) {
      return `(evidence collection failed: ${err.message})`;
    }
  }

  reviewPrompt(wpId, round, handoff, evidence) {
    const wp = this.registry.wp(wpId);
    return (
      `Review work package ${wpId}, round ${round}.${round > 1 ? " Previous feedback was sent to the implementor; re-inspect the current state." : ""}\n\n` +
      `WorkPackageBrief:\n${JSON.stringify(wp.brief, null, 2)}\n\n` +
      `Implementor handoff:\n${JSON.stringify(handoff, null, 2)}\n\n` +
      `Repository evidence collected by the supervisor:\n${evidence}\n\n` +
      `Inspect the worktree yourself (git diff/log, read the code, run tests where feasible), then reply with the verdict envelope.`
    );
  }

  async acceptancePhase(wpId, gen) {
    for (let round = 1; round <= this.budgets.maxAcceptRounds; round++) {
      this._guard(wpId);
      this.registry.upsertWp({ id: wpId, acceptRound: round });
      this.registry.setPhase(wpId, "accepting");
      const acceptance = this._ensureHandle({ role: "acceptance", wp: wpId });
      await acceptance.ensureProc();
      const wp = this.registry.wp(wpId);
      const prompt =
        `Perform acceptance testing for ${wpId} in this worktree.\n\n` +
        `WorkPackageBrief (note test_expectations, done_criteria, user_visible=${wp.brief?.user_visible ?? false}):\n${wp.brief ? JSON.stringify(wp.brief, null, 2) : "(no planner brief available — accept based on the task description, the diff and the repo)"}\n\n` +
        (round > 1 ? `Previous acceptance round found bugs the implementor claims to have fixed — re-verify everything below plus the fixes.\n` : "") +
        `If there is genuinely nothing user/integration-visible to test, reply result "not_applicable" with an explanation. ` +
        `Otherwise exercise the feature end-to-end and reply with the acceptance envelope.`;
      const env = await this.requestEnvelope(acceptance, prompt, { expect: ["acceptance", "escalation"], wp: wpId });
      if (env.type === "escalation") return this.pauseForCoordinator(wpId, "acceptance escalation", env.body);
      const result = env.body.result;
      this._log(`${wpId}: acceptance round ${round} → ${result}`);
      if (result === "approved" || result === "not_applicable") {
        return this.finalizeWp(wpId, result, env.body);
      }
      // rejected → bugs go back to the same implementor session.
      if (round < this.budgets.maxAcceptRounds) {
        const implementor = this.registry.currentImplementor(wpId);
        const handle = this.handles.get(implementor.sessionId);
        const bugPrompt =
          `Acceptance testing REJECTED ${wpId}. Fix these issues, re-run checks, amend the commit, ` +
          `then reply with an updated handoff envelope:\n\n${JSON.stringify(env.body.bugs ?? [], null, 2)}\nEvidence from acceptance:\n${env.body.evidence ?? ""}`;
        const next = await this.requestEnvelope(handle, bugPrompt, { expect: ["handoff", "escalation"], wp: wpId });
        if (next.type === "escalation") return this.pauseForCoordinator(wpId, "implementor escalation", next.body);
        continue;
      }
      this.registry.setPhase(wpId, "escalated", { escalationReason: "acceptance rejected twice", lastBugs: env.body.bugs });
      return this.pauseForCoordinator(wpId, "acceptance rejected twice", {
        reason: "Acceptance agent rejected the WP twice; implementor has had its chances.",
        suggestion: "Reassign to a fresh implementor with the bug list, or abort_wp.",
        bugs: env.body.bugs,
      }, { automatic: true });
    }
  }

  async finalizeWp(wpId, result, body) {
    const wp = this.registry.wp(wpId);
    // Accepted work always lands on the base branch: later worktrees branch off
    // the base tip, so anything a WP builds on must already be merged here.
    let mergeFailed = null;
    let integration;
    try {
      git(["merge", "--no-ff", "-m", `factory: accept ${wpId} (${result})`, wp.branch], this.repo);
      integration = `merged ${wp.branch} into ${this.baseBranch}`;
    } catch (err) {
      // Never leave the base checkout half-merged; a refused merge (e.g. dirty
      // tree) or a conflict must not corrupt the repo for later WPs.
      try { git(["merge", "--abort"], this.repo); } catch { /* nothing in progress */ }
      mergeFailed = err.message;
      integration = `merge FAILED (${mergeFailed}); ${wp.branch} left in place for manual integration`;
      this.registry.incident("merge_conflict", { wp: wpId, branch: wp.branch, error: mergeFailed });
    }
    if (wp.worktree) {
      removeWorktree({ repo: this.repo, path: wp.worktree });
      integration += "; worktree removed";
    }
    this.registry.setPhase(wpId, "accepted", { acceptanceResult: result, acceptedAt: new Date().toISOString(), integration });
    this._log(mergeFailed ? `⚠ ${wpId} accepted but ${integration}` : `✔ ${wpId} accepted (${result}); ${integration}`);
    // The WP is done: shut down its resident agent processes instead of letting
    // idle pi sessions pile up for the whole run (transcripts stay on disk).
    await this.releaseWpAgents(wpId);
    if (mergeFailed) {
      this.sendToCoordinator({
        kind: "incident",
        summary: `WP ${wpId} was accepted but merging ${wp.branch} into ${this.baseBranch} failed: ${mergeFailed}. The base branch did NOT advance; later WPs will not contain this work. Branch left in place.`,
        ask: "Decide: fix the base checkout (e.g. resolve dirty files / conflicts) and re-merge manually, reassign the WP, or abort. Reply with a directive.",
      }).catch(() => {});
    }
    await this.sendToCoordinator({
      kind: "wp_accepted",
      wp: wpId,
      title: wp.title,
      acceptanceResult: result,
      integration,
      remaining: this.registry.wps().filter((w) => !TERMINAL_PHASES.includes(w.phase ?? "pending")).map((w) => `${w.id}[${w.phase}]`),
    }).catch(() => {});
  }

  /** Shut down all resident agent processes of a finished WP (all generations). */
  async releaseWpAgents(wpId) {
    const sessions = this.registry.agentsForWp(wpId).map((a) => a.sessionId);
    let released = 0;
    for (const sessionId of sessions) {
      const handle = this.handles.get(sessionId);
      this.handles.delete(sessionId);
      if (!handle) continue;
      await handle.shutdown().catch(() => {});
      this.registry.upsertAgent({ sessionId, state: "closed", closedAt: new Date().toISOString() });
      released++;
    }
    if (released) this._log(`🧹 ${wpId}: shut down ${released} agent process(es)`);
  }

  /** MemAvailable in MB from /proc/meminfo, or null if unreadable. */
  memAvailableMb() {
    try {
      for (const line of readFileSync("/proc/meminfo", "utf8").split("\n")) {
        if (line.startsWith("MemAvailable:")) return (parseInt(line.split(/\s+/)[1], 10) || 0) / 1024;
      }
    } catch { /* no /proc */ }
    return null;
  }

  /** Kill agent processes orphaned by a previously dead run (crash/OOM kill).
   *  Factory agents are identifiable: pi RPC children with --session-dir inside
   *  this run's home. Transcripts survive on disk either way. */
  reapOrphanAgents() {
    const marker = join(this.home, "sessions");
    let pids;
    try { pids = readdirSync("/proc"); } catch { return; }
    let reaped = 0;
    for (const entry of pids) {
      if (!/^\d+$/.test(entry)) continue;
      const pid = Number(entry);
      if (pid === process.pid) continue;
      let cmd = "";
      try { cmd = readFileSync(`/proc/${entry}/cmdline`, "utf8").split("\0").join(" "); } catch { continue; }
      if (cmd.includes(marker) && cmd.includes("--mode rpc")) {
        try { process.kill(pid, "SIGTERM"); reaped++; } catch { /* already dead */ }
      }
    }
    if (reaped) this._log(`🧹 reaped ${reaped} orphaned agent process(es) from a previous run`);
  }

  /** Pause a WP and inform the coordinator; optionally propose reassignment. */
  pauseForCoordinator(wpId, why, body, { automatic = false } = {}) {
    this._log(`${wpId}: paused — ${why}`);
    return this.sendToCoordinator({
      kind: "escalation",
      wp: wpId,
      why,
      detail: body,
      ...(automatic ? { note: "Per factory policy this needs a coordinator decision: reassign to a fresh implementor or abort." } : {}),
    });
  }

  async reassignImplementor(wpId, note) {
    const wp = this.registry.wp(wpId);
    const current = this.registry.currentImplementor(wpId);
    const nextGen = (current?.rev ?? 1) + 1;
    if (nextGen > this.budgets.maxImplGenerations) {
      return this.replyCoordinator(
        `${wpId} already had ${current.rev} implementor generations (max ${this.budgets.maxImplGenerations}). Aborting instead — use abort_wp if you agree.`
      );
    }
    const digest = [wp.lastFeedback, wp.lastBugs?.join("\n"), note].filter(Boolean).join("\n---\n");
    this.registry.upsertWp({ id: wpId, phase: "implementing", implGen: nextGen, reviewRound: 0, acceptRound: 0, reassignNote: note });
    this._log(`↻ ${wpId}: reassigning to implementor generation ${nextGen}`);
    await this.implementationGeneration(wpId, nextGen, digest || "No extra note; start fresh from the brief and current worktree state.");
  }

  // ------------------------------------------------------------- watchdog
  startWatchdog() {
    this.watchdogTimer = setInterval(() => this.tick().catch((err) => this._log(`watchdog error: ${err.message}`)), 15_000);
    this.watchdogTimer.unref?.();
  }

  async tick() {
    if (this.stopped) return;
    // 1. Route side-channel messages from agent outboxes.
    for (const item of this.bus.scanOutbox()) {
      if (item._malformed) {
        this._log(`✉ malformed outbox message from ${item._from}: ${item._malformed.slice(0, 120)}`);
        continue;
      }
      const v = validateEnvelope(item, this.registry);
      if (!v.ok) {
        this._log(`✉ outbox envelope from ${item._from} rejected: ${v.errors.join("; ")}`);
        continue;
      }
      this.routeSideChannel(item);
    }
    // 2. Wall-clock budget per WP.
    for (const wp of this.registry.wps()) {
      if (TERMINAL_PHASES.includes(wp.phase ?? "pending") || wp.budgetNotified) continue;
      const ageMin = wp.dispatchedAt ? (Date.now() - new Date(wp.dispatchedAt).getTime()) / 60_000 : 0;
      if (ageMin > this.budgets.wpBudgetMin) {
        this.registry.upsertWp({ id: wp.id, budgetNotified: true });
        this.registry.incident("wp_budget_exceeded", { wp: wp.id, ageMin: Math.round(ageMin) });
        this.sendToCoordinator({
          kind: "incident",
          wp: wp.id,
          summary: `WP ${wp.id} has been active for ${Math.round(ageMin)}min (> budget ${this.budgets.wpBudgetMin}min). Phase: ${wp.phase}.`,
          ask: "Consider status check, reassignment, or abort_wp.",
        }).catch(() => {});
      }
    }
    // 3. Periodic status line.
    if (this.verbose) this._log(this.oneLineStatus());
    // 4. Run timeout → force wrap-up.
    if (!this.finished && this.runStartedAt && Date.now() - this.runStartedAt > this.budgets.runTimeoutMin * 60_000) {
      this._log("⏰ run timeout reached — forcing wrap-up");
      await this.forceFinish("Run timeout reached.");
    }
  }

  routeSideChannel(env) {
    // Side-channel notes are informational: deliver to the recipient's inbox
    // and, for queries directed at the coordinator, surface as an event.
    this.bus.recordDelivery({ ...env, _toSession: this.resolveRecipientSession(env) });
    if (env.to === "coordinator" || env.from === "coordinator") {
      this.sendToCoordinator({ kind: "side_channel_message", from: env.from, wp: env.wp ?? null, body: env.body }).catch(() => {});
    }
  }

  resolveRecipientSession(env) {
    if (env.to === "coordinator") return "coordinator";
    if (env.to === "supervisor") return "supervisor";
    if (!env.wp) return null;
    if (env.to === "implementor") return this.registry.currentImplementor(env.wp)?.sessionId ?? null;
    return this.registry.agentsForWp(env.wp).find((a) => a.role === env.to)?.sessionId ?? null;
  }

  oneLineStatus() {
    const wps = this.registry.wps().map((w) => `${w.id}[${w.phase ?? "pending"}${w.reviewRound ? `/r${w.reviewRound}` : ""}]`).join(" ");
    const alive = [...this.handles.values()].filter((h) => h.alive()).length;
    return `tick: ${wps || "(no wps)"} | live agents: ${alive}`;
  }

  // ------------------------------------------------------------- run lifecycle
  async run(specPathOrWps) {
    this.runStartedAt = Date.now();
    this.registry.data.repo = this.repo;
    this.registry.save();
    this.startWatchdog();
    this.reapOrphanAgents();

    // Import work packages.
    let wps;
    if (typeof specPathOrWps === "string") {
      const parsed = parseSpec(specPathOrWps);
      wps = parsed.wps.filter((w) => !w.done);
      this._log(`spec ${parsed.file}: ${wps.length} open work packages`);
    } else {
      wps = specPathOrWps;
    }
    // Preserve existing phases on resume: tasks.md checkboxes stay unticked
    // after acceptance, so re-importing would otherwise reset accepted WPs.
    for (const wp of wps) {
      const prev = this.registry.wp(wp.id);
      this.registry.upsertWp(prev?.phase ? { ...wp } : { ...wp, phase: "pending" });
    }

    // Coordinator.
    const coord = await this.spawnCoordinator();
    const wpList = this.registry.wps().map((w) => `- ${w.id}: ${w.title} [${w.phase ?? "pending"}]${w.context ? ` (${w.context})` : ""}`).join("\n");
    this.sendToCoordinator({
      kind: "kickoff",
      mission: `Deliver all work packages from the spec. Dispatch them with directives; one dispatch starts planning→implementation→review→acceptance for a WP. WPs marked done were completed previously — ignore them.`,
      work_packages: wpList.split("\n"),
      first_step: 'Emit {"op":"dispatch","wp":"<first pending WP id>"} to begin.',
    }).catch((err) => this._log(`kickoff failed: ${err.message}`));

    // Wait for completion signals: finish directive, or all-terminal + wrap-up.
    const wrapUpCheck = setInterval(() => this._maybeWrapUp().catch(() => {}), 30_000);
    wrapUpCheck.unref?.();
    while (!this.finished && !this.stopped) {
      await sleep(2000);
    }
    clearInterval(wrapUpCheck);
    await this.shutdown();
    const report = this.finished?.report ?? this.autoReport();
    const fence = "```";
    writeFileSync(join(this.home, "REPORT.md"), `# Factory run report\n\n${report}\n\n## Status snapshot\n\n${fence}\n${this.statusReport()}\n${fence}\n`);
    this._log(`✔ run complete — REPORT.md written to ${this.home}`);
    return this.finished ?? { report: this.autoReport(), byCoordinator: false };
  }

  async _maybeWrapUp() {
    if (this.finished || this.stopped) return;
    const wps = this.registry.wps();
    const allTerminal = wps.length > 0 && wps.every((w) => TERMINAL_PHASES.includes(w.phase ?? "pending"));
    const chainsSettled = [...this.wpChains.values()].length > 0;
    if (allTerminal && !this.wrapUpSent) {
      this.wrapUpSent = true;
      this._log("all WPs terminal — asking coordinator to finish");
      await this.sendToCoordinator({
        kind: "wrap_up",
        summary: "All work packages have reached a terminal state. Summarize the run and emit the finish directive with your report.",
      });
      // Give the coordinator a few minutes, then force.
      setTimeout(() => {
        if (!this.finished && !this.stopped) this.forceFinish("Wrap-up timeout: coordinator did not emit finish.").catch(() => {});
      }, 5 * 60_000).unref?.();
      return;
    }
    // Stalled-run nudge: nothing is in flight yet open WPs remain (e.g. the
    // coordinator forgot about a blocked/escalated/pending WP). Remind it, at
    // most every 5 minutes; resolution stays the coordinator's job.
    const open = wps.filter((w) => !TERMINAL_PHASES.includes(w.phase ?? "pending"));
    // Only WPs with an actually in-flight pipeline count; stale phases left
    // behind by a crash/restart must not silence the nudge.
    const anyActive = this.activeWps.size > 0;
    if (!anyActive && open.length && Date.now() - (this.lastStalledNudgeAt ?? 0) > 5 * 60_000) {
      this.lastStalledNudgeAt = Date.now();
      this._log(`⇅ stalled: no WP in flight, ${open.length} open — reminding coordinator`);
      await this.sendToCoordinator({
        kind: "stalled",
        summary:
          "No work package is currently in flight, but these are not finished yet. " +
          "Dispatch the next one(s) now. Blocked WPs can be retried with dispatch (a fresh planner runs); " +
          "use reassign only for WPs that already have a brief and worktree.",
        open: open.map((w) => `${w.id} [${w.phase}] ${String(w.title).slice(0, 90)}`),
      }).catch(() => {});
    }
  }

  async forceFinish(reason) {
    if (this.finished) return;
    this._log(`force finish: ${reason}`);
    this.finished = { report: this.autoReport(reason), byCoordinator: false };
  }

  autoReport(reason) {
    const lines = this.registry.wps().map((w) => `- **${w.id}** [${w.phase ?? "pending"}] ${w.title}${w.acceptanceResult ? ` (acceptance: ${w.acceptanceResult})` : ""}${w.error ? ` — ${w.error}` : ""}`);
    const incidents = this.registry.data.incidents.slice(-10).map((i) => `- ${i.ts} ${i.kind}: ${JSON.stringify(Object.fromEntries(Object.entries(i).filter(([k]) => !["ts", "kind"].includes(k))))}`);
    return [
      reason ? `_(forced: ${reason})_` : null,
      `## Work packages\n\n${lines.join("\n") || "(none)"}`,
      incidents.length ? `## Recent incidents\n\n${incidents.join("\n")}` : "",
    ]
      .filter(Boolean)
      .join("\n\n");
  }

  async shutdown() {
    this.stopped = true;
    clearInterval(this.watchdogTimer);
    for (const handle of this.handles.values()) {
      await handle.shutdown().catch(() => {});
    }
  }
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

// ------------------------------------------------------------------ AgentHandle
class AgentHandle {
  constructor(factory, { role, wp, sessionId, rev, cwd }) {
    this.factory = factory;
    this.role = role;
    this.wp = wp;
    this.sessionId = sessionId;
    this.rev = rev;
    this.cwd = cwd;
    this.proc = null;
    this.lastRecordAt = Date.now();
  }

  alive() {
    return !!this.proc && !this.proc.exited;
  }

  exited() {
    return !this.proc || this.proc.exited;
  }

  async ensureProc() {
    if (this.alive()) return;
    const f = this.factory;
    const proc = new PiRpcAgent({
      role: this.role,
      cwd: this.cwd,
      sessionId: this.sessionId,
      tools: f._toolsFor(this.role),
      model: f._modelFor(this.role),
      sessionDir: join(f.home, "sessions"),
      logDir: join(f.home, "logs"),
      systemPromptFile: join(f.home, "prompts", `${this.role}.md`),
      extraArgs: ["-e", f.extPath],
    });
    proc.start();
    // Heartbeat: ANY stdout record counts as activity.
    proc.recordHooks.add(() => {
      this.lastRecordAt = Date.now();
      f.registry.upsertAgent({ sessionId: this.sessionId, lastActivity: new Date().toISOString(), pid: proc.proc?.pid });
    });
    this.proc = proc;
    f.registry.upsertAgent({ sessionId: this.sessionId, state: "idle", spawnedAt: new Date().toISOString() });
    f._log(`⚡ spawned ${this.sessionId} (role=${this.role}${this.wp ? `, wp=${this.wp}` : ""}, cwd=${this.cwd})`);
  }

  async restartProc() {
    await this.proc?.shutdown(3000).catch(() => {});
    this.proc = null;
    await this.ensureProc();
  }

  async promptAndWait(prompt, opts) {
    await this.ensureProc();
    return this.proc.promptAndWait(prompt, opts);
  }

  async getLastAssistantTextSafe() {
    try {
      return await this.proc.getLastAssistantText();
    } catch {
      return null;
    }
  }

  async abortCurrent() {
    await this.proc?.abort();
  }

  async shutdown() {
    await this.proc?.shutdown();
  }
}