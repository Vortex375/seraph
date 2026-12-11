// Persistent registry: the single source of truth for WPs and agents.
// Written atomically on every mutation; read by `factory status` and the bus.
import { readFileSync, writeFileSync, renameSync, mkdirSync, existsSync } from "node:fs";
import { join, dirname } from "node:path";

export class Registry {
  constructor(home) {
    this.home = home;
    this.path = join(home, "registry.json");
    mkdirSync(home, { recursive: true });
    if (existsSync(this.path)) {
      this.data = JSON.parse(readFileSync(this.path, "utf8"));
    } else {
      this.data = { runId: null, repo: null, wps: {}, agents: {}, incidents: [], updatedAt: null };
    }
  }

  save() {
    this.data.updatedAt = new Date().toISOString();
    const tmp = `${this.path}.tmp`;
    writeFileSync(tmp, JSON.stringify(this.data, null, 2));
    renameSync(tmp, this.path);
  }

  // ---- work packages ----------------------------------------------------
  upsertWp(wp) {
    this.data.wps[wp.id] = { ...(this.data.wps[wp.id] ?? {}), ...wp };
    this.save();
    return this.data.wps[wp.id];
  }

  wp(id) {
    return this.data.wps[id];
  }

  wps() {
    return Object.values(this.data.wps);
  }

  /** WP phases: pending → planning → implementing → reviewing → accepting → accepted
   *  (or blocked | failed at any point). */
  setPhase(wpId, phase, extra = {}) {
    return this.upsertWp({ id: wpId, phase, ...extra });
  }

  // ---- agents ------------------------------------------------------------
  upsertAgent(agent) {
    this.data.agents[agent.sessionId] = { ...(this.data.agents[agent.sessionId] ?? {}), ...agent };
    this.save();
    return this.data.agents[agent.sessionId];
  }

  agent(sessionId) {
    return this.data.agents[sessionId];
  }

  agents() {
    return Object.values(this.data.agents);
  }

  agentsForWp(wpId) {
    return this.agents().filter((a) => a.wp === wpId);
  }

  /** Current implementor session for a WP (highest revision). */
  currentImplementor(wpId) {
    const list = this.agentsForWp(wpId).filter((a) => a.role === "implementor");
    return list.sort((a, b) => (b.rev ?? 1) - (a.rev ?? 1))[0];
  }

  // ---- incidents ----------------------------------------------------------
  incident(kind, detail) {
    const entry = { ts: new Date().toISOString(), kind, ...detail };
    this.data.incidents.push(entry);
    // Keep the log bounded.
    if (this.data.incidents.length > 500) this.data.incidents.splice(0, this.data.incidents.length - 500);
    this.save();
    return entry;
  }
}