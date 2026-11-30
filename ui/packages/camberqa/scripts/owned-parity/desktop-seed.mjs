import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

export function createSeed(file, migrationsDir, workspace, agent, { priorHistory = true } = {}) {
  const db = new DatabaseSync(file);
  try {
    const migrations = readdirSync(migrationsDir)
      .filter((f) => f.endsWith(".up.sql"))
      .sort();
    for (const name of migrations) db.exec(readFileSync(join(migrationsDir, name), "utf8"));
    db.exec(
      "CREATE TABLE acp_nav_migrations (version uint64, dirty bool); CREATE UNIQUE INDEX version_unique ON acp_nav_migrations(version)",
    );
    db.prepare("INSERT INTO acp_nav_migrations VALUES (?,0)").run(
      Number(migrations.at(-1).split("_")[0]),
    );
    db.prepare(
      "INSERT INTO projects(path,name,created_at,updated_at) VALUES(?,'fixture-workspace',?,?)",
    ).run(workspace, epoch, epoch);
    if (priorHistory)
      db.prepare(
        "INSERT INTO conversations(id,workspace_path,agent_server,session_id,cwd,title,created_at,touched_at) VALUES('previous-chat',?,?,'session-99',?,'Prior fixture chat',?,?)",
      ).run(workspace, agent, workspace, epoch, epoch);
  } finally {
    db.close();
  }
}
const epoch = "2025-01-01T12:00:00Z";

export function seedHistory(workspace) {
  return {
    cwd: workspace,
    updates: [
      {
        sessionUpdate: "user_message_chunk",
        content: { type: "text", text: "Prior fixture question" },
        messageId: "old-message",
      },
      {
        sessionUpdate: "agent_message_chunk",
        content: { type: "text", text: "Prior fixture answer." },
      },
    ],
  };
}
