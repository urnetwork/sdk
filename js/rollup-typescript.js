import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm, stat } from "node:fs/promises";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { basename, dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const root = dirname(fileURLToPath(import.meta.url));
const run = promisify(execFile);

const isFile = async (path) => {
  try {
    return (await stat(path)).isFile();
  } catch {
    return false;
  }
};

// Our bundles have local TypeScript sources and explicit external packages.
// tsc compiles the package's sources once per bundle, and each module of the
// bundle keeps its source's path and reads what tsc wrote for it, without a
// glob matcher in the build. TypeScript 7 has no compiler api to call instead.
export function typescript(tsconfig) {
  const configPath = resolve(tsconfig);
  let outDir;

  return {
    name: "sdk-typescript",
    async buildStart() {
      this.addWatchFile(configPath);
      const tsc = join(dirname(createRequire(configPath).resolve("typescript/package.json")), "bin", "tsc");
      outDir = await mkdtemp(join(tmpdir(), "sdk-typescript-"));
      try {
        await run(process.execPath, [
          tsc, "-p", configPath, "--rootDir", root, "--outDir", outDir,
          "--noEmit", "false", "--declaration", "false", "--declarationMap", "false", "--sourceMap", "true",
          "--pretty", "false",
        ]);
      } catch (error) {
        this.error(error.stdout || error.message);
      }
    },
    async resolveId(source, importer) {
      if (!importer || !/^\.{1,2}\//.test(source)) return null;
      const path = resolve(dirname(importer), source);
      for (const file of [path, `${path}.ts`, `${path}.tsx`, join(path, "index.ts"), join(path, "index.tsx")]) {
        if (/\.(tsx?|json)$/.test(file) && !/\.d\.ts$/.test(file) && (await isFile(file))) return file;
      }
      return null;
    },
    async load(id) {
      if (!/\.tsx?$/.test(id)) return null;
      const output = join(outDir, relative(root, id).replace(/\.tsx?$/, ".js"));
      const [code, map] = await Promise.all([readFile(output, "utf8"), readFile(`${output}.map`, "utf8")]);
      // the map names its source from where tsc wrote it; rollup reads it from the module's own place
      return { code, map: { ...JSON.parse(map), sources: [basename(id)], sourceRoot: "" } };
    },
    async closeBundle() {
      await rm(outDir, { recursive: true, force: true });
    },
  };
}
