import * as fs from "node:fs";
import * as path from "node:path";

/** Keep active old QA leases reachable without moving a running instance's files. */
export function sharedDirectory(primary: string, legacy: string): string {
  const current = fs.existsSync(primary);
  const previous = fs.existsSync(legacy);
  if (current && previous) {
    if (fs.realpathSync(primary) !== fs.realpathSync(legacy)) {
      throw new Error(
        `Separate QA directories exist at ${primary} and ${legacy}; reconcile them after their sessions exit.`,
      );
    }
    return primary;
  }
  const source = previous ? legacy : primary;
  fs.mkdirSync(source, { recursive: true });
  const alias = previous ? primary : legacy;
  try {
    fs.symlinkSync(path.relative(path.dirname(alias), source), alias, "dir");
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
    if (fs.realpathSync(alias) !== fs.realpathSync(source)) throw error;
  }
  return primary;
}

export function legacyStateFile(file: string): string {
  return file.replace(/\/amberqa-/, "/camberqa-");
}

export function amberCommand(command: string): string {
  return command === "focusCamber" ? "focusAmber" : command.replace(/^camberqa/, "amberqa");
}

export function legacyCommand(command: string): string {
  return command === "focusAmber" ? "focusCamber" : command.replace(/^amberqa/, "camberqa");
}
