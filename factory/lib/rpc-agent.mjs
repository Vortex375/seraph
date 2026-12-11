// pi RPC-mode client for the software factory.
// Speaks the JSONL protocol (pi docs/rpc.md) over a child process: one agent
// session per process, commands on stdin, responses + events on stdout.
import { spawn } from "node:child_process";
import { openSync } from "node:fs";

let nextId = 1;

export class RpcError extends Error {
  constructor(msg) {
    super(msg);
    this.name = "RpcError";
  }
}

export class PiRpcAgent {
  /**
   * @param {{role: string, cwd: string, sessionId: string, tools?: string,
   *          model?: string, sessionDir?: string, logDir?: string,
   *          systemPromptFile?: string, extraArgs?: string[]}} opts
   */
  constructor(opts) {
    this.role = opts.role;
    this.cwd = opts.cwd;
    this.sessionId = opts.sessionId;
    this.tools = opts.tools;
    this.model = opts.model ?? process.env.FACTORY_MODEL;
    this.sessionDir = opts.sessionDir;
    this.logDir = opts.logDir;
    this.systemPromptFile = opts.systemPromptFile;
    this.extraArgs = opts.extraArgs ?? [];
    this.pending = new Map();
    this.listeners = new Set();
    this.recordHooks = new Set(); // fired for EVERY stdout record (heartbeat source)
    this.proc = null;
    this.exited = false;
  }

  static childEnv() {
    // Strip harness-specific env (PI_*, T3_*) so children behave like plain pi.
    const env = {};
    for (const [k, v] of Object.entries(process.env)) {
      if (!/^(PI_|T3_)/.test(k)) env[k] = v;
    }
    return env;
  }

  start() {
    const args = ["--mode", "rpc", "--name", this.role];
    if (this.sessionId) args.push("--session-id", this.sessionId);
    if (this.tools) args.push("--tools", this.tools);
    if (this.model) args.push("--model", this.model);
    if (this.sessionDir) args.push("--session-dir", this.sessionDir);
    if (this.systemPromptFile) args.push("--append-system-prompt", this.systemPromptFile);
    args.push(...this.extraArgs);

    let errFd = "inherit";
    if (this.logDir) errFd = openSync(`${this.logDir}/${this.sessionId}.stderr.log`, "a");
    this.proc = spawn("pi", args, {
      cwd: this.cwd,
      env: { ...PiRpcAgent.childEnv(), FACTORY_ROLE: this.role, FACTORY_SESSION_ID: this.sessionId },
      stdio: ["pipe", "pipe", errFd],
    });
    this.proc.stdin.on("error", () => {});
    let buf = "";
    this.proc.stdout.on("data", (chunk) => {
      buf += chunk.toString("utf8");
      let idx;
      // Split on LF only — Unicode separators are valid inside JSON strings.
      while ((idx = buf.indexOf("\n")) !== -1) {
        const line = buf.slice(0, idx).replace(/\r$/, "");
        buf = buf.slice(idx + 1);
        if (!line.trim()) continue;
        let rec;
        try {
          rec = JSON.parse(line);
        } catch {
          continue; // unparsable stdout is a pi bug, not ours to fix
        }
        for (const hook of this.recordHooks) {
          try {
            hook(rec);
          } catch {}
        }
        this.#handleLine(rec);
      }
    });
    this.proc.on("exit", (code, signal) => {
      this.exited = true;
      for (const { reject, timer } of this.pending.values()) {
        clearTimeout(timer);
        reject(new RpcError(`[${this.sessionId}] exited before response (code=${code}, signal=${signal})`));
      }
      this.pending.clear();
    });
    return this;
  }

  #handleLine(rec) {
    if (rec.type === "response" && rec.id && this.pending.has(rec.id)) {
      const { resolve, reject, timer } = this.pending.get(rec.id);
      this.pending.delete(rec.id);
      clearTimeout(timer);
      if (rec.success) resolve(rec.data ?? {});
      else reject(new RpcError(`[${this.sessionId}] command '${rec.command}' failed: ${rec.error}`));
      return;
    }
    for (const fn of this.listeners) {
      try {
        fn(rec);
      } catch {}
    }
  }

  send(command, timeoutMs = 30_000) {
    return new Promise((resolve, reject) => {
      if (!this.proc || this.exited) return reject(new RpcError(`[${this.sessionId}] not running`));
      const id = `req-${nextId++}`;
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new RpcError(`[${this.sessionId}] command '${command.type}' timed out`));
      }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      this.proc.stdin.write(JSON.stringify({ id, ...command }) + "\n");
    });
  }

  onEvent(fn) {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  /** Fire-and-forget message: queues behind current work if the agent is busy. */
  async notify(message) {
    try {
      return await this.send({ type: "prompt", message, streamingBehavior: "followUp" });
    } catch (err) {
      // Fallback for pi versions that reject streamingBehavior on prompt.
      return this.send({ type: "follow_up", message });
    }
  }

  /** Send a prompt and wait until the session settles (nothing left to do automatically). */
  async promptAndWait(message, { timeoutMs = 600_000, onDelta } = {}) {
    const unsub = onDelta
      ? this.onEvent((rec) => {
          if (rec.type === "message_update" && rec.assistantMessageEvent?.type === "text_delta") {
            onDelta(rec.assistantMessageEvent.delta);
          }
        })
      : null;
    try {
      const resp = await this.notify(message);
      if (resp.disposition === "handled") return { disposition: "handled" };
      const deadline = Date.now() + timeoutMs;
      await new Promise((resolve, reject) => {
        const finish = (err) => {
          off();
          clearInterval(poll);
          this.proc?.removeListener("exit", onExit);
          err ? reject(err) : resolve();
        };
        const off = this.onEvent((rec) => {
          if (rec.type === "agent_settled") finish();
        });
        // A dead child will never emit agent_settled — surface it immediately.
        const onExit = (code, signal) => finish(new RpcError(`[${this.sessionId}] child exited during run (code=${code}, signal=${signal})`));
        this.proc?.on("exit", onExit);
        const poll = setInterval(() => {
          if (Date.now() > deadline) finish(new RpcError(`[${this.sessionId}] promptAndWait timed out after ${timeoutMs}ms`));
        }, 1000);
      });
      return { disposition: resp.disposition };
    } finally {
      unsub?.();
    }
  }

  async abort() {
    try {
      await this.send({ type: "abort" }, 15_000);
    } catch {}
  }

  async getLastAssistantText() {
    const data = await this.send({ type: "get_last_assistant_text" });
    return data.text;
  }

  async getState() {
    return this.send({ type: "get_state" });
  }

  /** Simulate a crash: immediate death, no orderly shutdown. */
  kill9() {
    try {
      this.proc?.kill("SIGKILL");
    } catch {}
  }

  async waitForExit(timeoutMs = 5000) {
    if (!this.proc) return null;
    if (this.proc.exitCode !== null || this.proc.signalCode !== null) {
      return { exitCode: this.proc.exitCode, signalCode: this.proc.signalCode };
    }
    return new Promise((resolve) => {
      const t = setTimeout(() => resolve(null), timeoutMs);
      this.proc.once("exit", (code, signal) => {
        clearTimeout(t);
        resolve({ exitCode: code, signalCode: signal });
      });
    });
  }

  async shutdown(graceMs = 8000) {
    if (!this.proc || this.exited) return;
    this.proc.stdin.end();
    const result = await this.waitForExit(graceMs);
    if (result === null) this.kill9();
  }
}