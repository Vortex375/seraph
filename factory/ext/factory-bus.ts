// Factory bus extension: gives every agent session send_message / read_inbox.
// Loaded with `pi -e <this file>`; configured purely via environment:
//   FACTORY_HOME        factory run home directory
//   FACTORY_SESSION_ID  this session's id (supervisor sets it at spawn)
// Messages are appended to the outbox; the supervisor scans, validates and
// routes them. Pipeline transitions still use final-reply envelopes — this is
// the side channel for queries/status notes.

import { appendFileSync, mkdirSync, readFileSync, existsSync } from "node:fs";
import { join } from "node:path";

interface Envelope {
  from: string;
  to: string;
  type: string;
  wp?: string | null;
  body: unknown;
}

const VALID_TYPES = ["handoff", "verdict", "brief", "acceptance", "directive", "escalation", "query", "status", "note"];
const VALID_TARGETS = ["implementor", "reviewer", "planner", "acceptance", "coordinator", "supervisor"];

export default function factoryBusExtension(pi: any) {
  const home: string | undefined = process.env.FACTORY_HOME;
  const sessionId: string = process.env.FACTORY_SESSION_ID ?? "unknown-session";

  pi.registerTool({
    name: "send_message",
    label: "Send Factory Message",
    description:
      "Send a side-channel message to another factory agent or the coordinator/supervisor. " +
      "Use for queries, status notes, or coordination — NOT for pipeline transitions " +
      "(handoff/verdict/brief/acceptance/directive must be your final reply envelope instead).",
    promptGuidelines: [
      "Use send_message for questions or side-channel notes to other factory participants; pipeline transitions (handoff, verdict, brief, acceptance, directive) must be produced as your final reply JSON envelope, not via send_message.",
    ],
    parameters: {
      type: "object",
      properties: {
        to: { type: "string", description: `Target role: one of ${VALID_TARGETS.join(", ")}` },
        type: { type: "string", description: `Message type: one of ${VALID_TYPES.filter((t) => t !== "handoff" && t !== "verdict" && t !== "brief" && t !== "acceptance" && t !== "directive").join(", ")}` },
        wp: { type: ["string", "null"], description: "Work package id this concerns, if any" },
        body: { type: "string", description: "Message body (plain text or JSON string)" },
      },
      required: ["to", "type", "body"],
      additionalProperties: false,
    } as any,
    async execute(_toolCallId: string, params: any) {
      if (!home) {
        return { content: [{ type: "text", text: "send_message unavailable: FACTORY_HOME not set" }], details: { ok: false }, isError: true } as never;
      }
      const env: Envelope = {
        from: sessionId,
        to: params.to,
        type: params.type,
        wp: params.wp ?? null,
        body: params.body,
      };
      // Local sanity check so the model gets fast feedback; the supervisor
      // re-validates authoritatively against the registry.
      if (!VALID_TARGETS.includes(env.to)) {
        return { content: [{ type: "text", text: `Rejected: '${env.to}' is not a known target (${VALID_TARGETS.join(", ")}).` }], details: { ok: false }, isError: true } as never;
      }
      let parsed: unknown = env.body;
      try {
        parsed = JSON.parse(params.body);
      } catch {}
      env.body = parsed;
      const dir = join(home, "bus", "outbox");
      mkdirSync(dir, { recursive: true });
      appendFileSync(join(dir, `${sessionId}.jsonl`), JSON.stringify(env) + "\n");
      return {
        content: [{ type: "text", text: `Message queued for ${env.to} (${env.type}). The supervisor will route and deliver it.` }],
        details: { ok: true, envelope: env },
      } as never;
    },
  } as any);

  pi.registerTool({
    name: "read_inbox",
    label: "Read Factory Inbox",
    description: "Read messages previously delivered to this factory session (audit trail).",
    parameters: {
      type: "object",
      properties: { limit: { type: "number", description: "Max recent messages to return (default 20)" } },
      additionalProperties: false,
    } as any,
    async execute(_toolCallId: string, params: any) {
      if (!home) {
        return { content: [{ type: "text", text: "read_inbox unavailable: FACTORY_HOME not set" }], details: { ok: false }, isError: true } as never;
      }
      const file = join(home, "bus", "inbox", `${sessionId}.jsonl`);
      if (!existsSync(file)) {
        return { content: [{ type: "text", text: "Inbox empty." }], details: { messages: [] } } as never;
      }
      const limit = Math.min(Math.max(Number(params?.limit) || 20, 1), 100);
      const lines = readFileSync(file, "utf8").split("\n").filter((l) => l.trim());
      const messages = lines.slice(-limit).map((l) => {
        try {
          return JSON.parse(l);
        } catch {
          return { raw: l };
        }
      });
      return {
        content: [{ type: "text", text: JSON.stringify(messages, null, 2) }],
        details: { messages },
      } as never;
    },
  } as any);
}