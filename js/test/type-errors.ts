// What tsc says about lines that use the package's declarations. TypeScript 7
// has no compiler api, so the lines are compiled from a file of their own,
// outside the package, with their "../src/" imports made absolute.
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const src = fileURLToPath(new URL("../src/", import.meta.url));
const tsc = join(dirname(createRequire(import.meta.url).resolve("typescript/package.json")), "bin", "tsc");

/** The diagnostics of `source`, strict and for ES2022, one per line; none when it compiles. */
export function typeErrors(source: string, module: "ESNext" | "NodeNext"): string[] {
  const dir = mkdtempSync(join(tmpdir(), "sdk-types-"));
  try {
    const file = join(dir, "fixture.mts");
    writeFileSync(file, source.replaceAll('"../src/', `"${src}`));
    const resolution = module === "ESNext" ? ["--moduleResolution", "bundler"] : [];
    const result = spawnSync(
      process.execPath,
      [tsc, "--strict", "--noEmit", "--skipLibCheck", "--target", "ES2022", "--module", module, ...resolution, "--pretty", "false", file],
      { cwd: dir, encoding: "utf8" },
    );
    if (result.error) throw result.error;
    const lines = `${result.stdout}${result.stderr}`.split("\n").filter((line) => line !== "");
    return result.status === 0 || lines.length !== 0 ? lines : [`tsc exited ${result.status}`];
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}
