// Managed by dfs-cli: Pi stop adapter
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

type Verdict =
  | { status: "pass"; basis: "receipt"; tree_hash: string }
  | { status: "clean" }
  | { status: "blocked"; reason: string; retry: boolean }
  | { status: "unavailable"; reason: string };

const unavailable = (reason: string): Verdict => ({ status: "unavailable", reason });
const invalidReply = (): Verdict =>
  unavailable("dfs-cli returned an invalid dfs-stop/1 verdict; align dfs-cli version and re-run install --agent pi.");

const hasExactKeys = (value: Record<string, unknown>, keys: string[]): boolean => {
  const actual = Object.keys(value);
  return actual.length === keys.length && keys.every((key) => Object.hasOwn(value, key));
};

function parseVerdict(raw: string): Verdict {
  const reply = JSON.parse(raw);
  if (!reply || typeof reply !== "object" || Array.isArray(reply)) return invalidReply();
  const record = reply as Record<string, unknown>;
  if (!Object.hasOwn(record, "schema") || record.schema !== "dfs-stop/1" ||
    !Object.hasOwn(record, "status") || typeof record.status !== "string") {
    return invalidReply();
  }

  switch (record.status) {
    case "pass": {
      const validHash = typeof record.tree_hash === "string" && /^[0-9a-f]{40}(?:[0-9a-f]{24})?$/.test(record.tree_hash);
      if (!hasExactKeys(record, ["schema", "status", "basis", "tree_hash"]) || record.basis !== "receipt" || !validHash) {
        return invalidReply();
      }
      return { status: "pass", basis: "receipt", tree_hash: record.tree_hash as string };
    }
    case "clean":
      return hasExactKeys(record, ["schema", "status"]) ? { status: "clean" } : invalidReply();
    case "blocked": {
      const validReason = typeof record.reason === "string" && record.reason.trim().length > 0;
      if (!hasExactKeys(record, ["schema", "status", "reason", "retry"]) || !validReason || typeof record.retry !== "boolean") {
        return invalidReply();
      }
      return { status: "blocked", reason: record.reason as string, retry: record.retry as boolean };
    }
    case "unavailable": {
      const validReason = typeof record.reason === "string" && record.reason.trim().length > 0;
      if (!hasExactKeys(record, ["schema", "status", "reason"]) || !validReason) return invalidReply();
      return { status: "unavailable", reason: record.reason as string };
    }
    default:
      return invalidReply();
  }
}

async function checkStop(pi: ExtensionAPI, ctx: ExtensionContext): Promise<Verdict> {
  try {
    const result = await pi.exec("dfs-cli", ["check", "--mode", "stop", "--pi-hook"], {
      cwd: ctx.cwd,
      timeout: 10_000,
      maxBuffer: 16_384,
    });
    if (result.code !== 0 || result.killed || result.truncated || result.stderr !== "" || !result.stdout.trim()) {
      return unavailable("dfs-cli --pi-hook did not complete cleanly; if this dfs-cli is older than the extension, install the matching dfs-cli version and re-run install --agent pi.");
    }
    return parseVerdict(result.stdout);
  } catch {
    return unavailable("dfs-cli --pi-hook failed to run or reply; verify the paired dfs-cli on Pi's PATH.");
  }
}

const MAX_RETRIES = 3;

export default function dfsStop(pi: ExtensionAPI): void {
  let retries = 0;
  let verdict: Verdict = unavailable("Pi settled without completing the DFS check.");
  pi.on("agent_before_settle", async (event, ctx) => {
    if (event.outcome !== "completed") {
      verdict = unavailable("Pi did not complete the model run; DFS was not verified.");
      return;
    }
    verdict = await checkStop(pi, ctx);
    if (verdict.status !== "blocked" || !verdict.retry || retries >= MAX_RETRIES) return;
    retries += 1;
    return {
      entries: [...event.entries, {
        type: "custom_message",
        customType: "dfs-stop",
        content: verdict.reason,
        display: true,
      }],
      continue: true,
    };
  });
  pi.on("agent_settled", (event, ctx) => {
    const final: Verdict = event.aborted ? unavailable("Pi was aborted.") : verdict;
    // Do not pollute JSON/RPC stdout or misrepresent Pi's own exit code.
    if (ctx.mode !== "tui") process.stderr.write("[DFS-PI] " + JSON.stringify(final) + "\n");
    if (ctx.hasUI) {
      if (final.status === "clean") {
        ctx.ui.notify("DFS: 无需 Stop 验证（工作树干净或仅私有目录变更）。", "info");
      } else if (final.status !== "pass") {
        ctx.ui.notify(final.reason, "warning");
      }
    }
    retries = 0;
    verdict = unavailable("Pi settled without completing the DFS check.");
  });
}
