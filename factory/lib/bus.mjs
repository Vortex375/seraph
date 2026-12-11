// Message bus: filesystem-backed agent outboxes/inboxes + envelope validation.
// Agents append to <home>/bus/outbox/<sessionId>.jsonl via the send_message
// tool; the supervisor scans, validates against the registry, routes copies to
// the recipient inbox, and pushes deliveries over RPC. Pipeline transitions
// normally arrive via final-reply envelopes instead; the outbox is the
// side-channel and its messages are subject to the same validation.
import { readFileSync, writeFileSync, appendFileSync, mkdirSync, existsSync, renameSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { ENVELOPE_TYPES, VALID_TARGETS } from "./prompts.mjs";

// Side-channel types any role may use via send_message (non-pipeline).
const SIDE_CHANNEL = ["query", "status", "note"];

const STATE_FILE = "state.json";

export class Bus {
  constructor(home) {
    this.home = home;
    this.dir = join(home, "bus");
    this.inboxDir = join(this.dir, "inbox");
    this.outboxDir = join(this.dir, "outbox");
    mkdirSync(this.inboxDir, { recursive: true });
    mkdirSync(this.outboxDir, { recursive: true });
    const statePath = join(this.dir, STATE_FILE);
    this.offsets = existsSync(statePath) ? JSON.parse(readFileSync(statePath, "utf8")) : {};
    // Delivery log for audits + rate limiting: one JSON line per routed message.
    this.logPath = join(this.dir, "delivery-log.jsonl");
  }

  _saveState() {
    const p = join(this.dir, STATE_FILE);
    const tmp = `${p}.tmp`;
    writeFileSync(tmp, JSON.stringify(this.offsets, null, 2));
    renameSync(tmp, p);
  }

  /**
   * Scan all outbox files for new lines since last scan.
   * @returns new envelope objects (already parsed), malformed lines reported.
   */
  scanOutbox() {
    const fresh = [];
    let stateChanged = false;
    for (const name of existsSync(this.outboxDir) ? readdirSync(this.outboxDir) : []) {
      if (!name.endsWith(".jsonl")) continue;
      const file = join(this.outboxDir, name);
      const sessionId = name.replace(/\.jsonl$/, "");
      const seen = this.offsets[name] ?? 0;
      let lines;
      try {
        lines = readFileSync(file, "utf8").split("\n");
      } catch {
        continue;
      }
      for (let i = seen; i < lines.length; i++) {
        const line = lines[i].trim();
        if (!line) continue;
        try {
          fresh.push({ ...JSON.parse(line), _file: name, _from: sessionId });
        } catch {
          fresh.push({ _malformed: line.slice(0, 300), _from: sessionId });
        }
      }
      if (lines.length !== seen) {
        this.offsets[name] = lines.length;
        stateChanged = true;
      }
    }
    if (stateChanged) this._saveState();
    return fresh;
  }

  /** Deliver a copy to the recipient's inbox file (audit + read_inbox tool). */
  recordDelivery(env) {
    const toSession = env.to === "coordinator" || env.to === "supervisor" ? env.to : env._toSession;
    if (toSession) {
      appendFileSync(join(this.inboxDir, `${toSession}.jsonl`), JSON.stringify(env) + "\n");
    }
    appendFileSync(this.logPath, JSON.stringify({ ts: new Date().toISOString(), ...env }) + "\n");
  }

  /** Messages delivered between a pair in the last hourMs (for rate limits). */
  recentDeliveries(from, to, hourMs = 3_600_000) {
    if (!existsSync(this.logPath)) return 0;
    const cutoff = Date.now() - hourMs;
    let n = 0;
    for (const line of readFileSync(this.logPath, "utf8").split("\n")) {
      if (!line.trim()) continue;
      try {
        const e = JSON.parse(line);
        if (e.from === from && e.to === to && new Date(e.ts).getTime() > cutoff) n++;
      } catch {}
    }
    return n;
  }
}

/** Validate an envelope against registry knowledge. Returns {ok, errors}. */
export function validateEnvelope(env, registry) {
  const errors = [];
  if (!env || typeof env !== "object") return { ok: false, errors: ["not an object"] };
  const from = env.from ?? env._from;
  if (!from) errors.push("missing 'from'");
  if (!env.type) errors.push("missing 'type'");
  if (!env.to) errors.push("missing 'to'");
  else if (!VALID_TARGETS.includes(env.to)) errors.push(`unknown target '${env.to}' (valid: ${VALID_TARGETS.join(", ")})`);

  // Sender role check: derive from registry when possible.
  const senderAgent = registry.agent(from);
  if (senderAgent) {
    const allowed = ENVELOPE_TYPES[senderAgent.role] ?? [];
    if (env.type === "directive" && senderAgent.role !== "coordinator") {
      errors.push("only the coordinator may send directives");
    } else if (
      allowed.length &&
      !allowed.includes(env.type) &&
      !SIDE_CHANNEL.includes(env.type) &&
      env.type !== "event" &&
      env.type !== "correction"
    ) {
      errors.push(`role '${senderAgent.role}' may not send type '${env.type}' (allowed: ${[...allowed, ...SIDE_CHANNEL].join(", ")})`);
    }
  }

  // WP-scoped types must reference a known WP unless explicitly global.
  if (["handoff", "verdict", "brief", "acceptance"].includes(env.type)) {
    if (!env.wp || !registry.wp(env.wp)) errors.push(`type '${env.type}' requires a known 'wp' id`);
  }

  // Type-specific body checks (cheap structural ones only).
  if (env.type === "verdict" && !["APPROVE", "REJECT"].includes(String(env.body?.verdict).toUpperCase())) {
    errors.push("verdict body.verdict must be APPROVE or REJECT");
  }
  if (env.type === "acceptance" && !["approved", "rejected", "not_applicable"].includes(env.body?.result)) {
    errors.push("acceptance body.result must be approved|rejected|not_applicable");
  }
  if (env.type === "directive" && !env.body?.op) {
    errors.push("directive body.op is required");
  }
  return { ok: errors.length === 0, errors };
}

