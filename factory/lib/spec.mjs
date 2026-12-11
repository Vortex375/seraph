// Spec ingestion: turn a speckit-style spec directory/file into work packages.
// Convention: markdown task lines `- [ ] T001 <title>` (T-number optional) in
// tasks.md (preferred) or spec.md. Each unchecked task becomes one WP; checked
// tasks (`- [x]`) are imported as already done. Headings above the task are
// kept as context.
import { readFileSync, existsSync } from "node:fs";
import { join } from "node:path";

const TASK_RE = /^-\s*\[( |x|X)\]\s*(?:T(\d+)\s*[:.)]?\s+)?(.+?)\s*$/;

export function slugify(text, max = 40) {
  return (
    text
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, max)
      .replace(/-+$/g, "") || "wp"
  );
}

/**
 * @param {string} specPath directory containing tasks.md/spec.md, or a file
 * @returns {{slug: string, wps: Array<{id,title,context:string,done:boolean,source:string}>}}
 */
export function parseSpec(specPath) {
  let dir = specPath;
  let file = null;
  if (existsSync(specPath) && !specPath.endsWith("/")) {
    try {
      const st = readFileSync(specPath, "utf8");
      if (st.length < 5_000_000 && /[#\-]/.test(st) && !existsSync(join(specPath, "tasks.md"))) {
        // A plain file was passed.
        file = specPath;
      }
    } catch {}
  }
  if (!file) {
    for (const candidate of ["tasks.md", "spec.md", "plan.md"]) {
      const p = join(dir, candidate);
      if (existsSync(p)) {
        file = p;
        break;
      }
    }
  }
  if (!file || !existsSync(file)) {
    throw new Error(`No tasks.md/spec.md/plan.md found at ${specPath}`);
  }

  const lines = readFileSync(file, "utf8").split("\n");
  const wps = [];
  const headingStack = [];
  let counter = 0;
  for (const line of lines) {
    const h = line.match(/^(#{1,6})\s+(.*)$/);
    if (h) {
      headingStack[h[1].length - 1] = h[2].trim();
      headingStack.length = h[1].length;
      continue;
    }
    const m = line.match(TASK_RE);
    if (!m) continue;
    counter++;
    const [, , , title] = m;
    const context = headingStack.filter(Boolean).join(" › ");
    wps.push({
      id: `WP-${String(counter).padStart(3, "0")}`,
      title: title.trim(),
      context,
      done: false, // checkbox state captured below
      source: file,
      _checked: m[1].toLowerCase() === "x",
    });
  }
  for (const wp of wps) {
    wp.done = wp._checked;
    delete wp._checked;
  }
  const slug = slugify(file.split("/").slice(-2, -1)[0] ?? file);
  return { slug, file, wps };
}