import { build } from "vite";
import vue from "@vitejs/plugin-vue";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
const dir = await mkdtemp(join(tmpdir(), "platform-components-"));
try {
  await writeFile(join(dir, "package.json"), '{"type":"module"}');
  await build({
    configFile: false, plugins: [vue()], logLevel: "warn",
    build: { target: "esnext", lib: { entry: fileURLToPath(new URL("./component-smoke.ts", import.meta.url)), formats:["es"], fileName: () => "smoke.mjs" }, minify:false, outDir:dir, emptyOutDir:false,
      rollupOptions: { external: ["node:assert/strict"] } }
  });
  await import(pathToFileURL(join(dir,"smoke.mjs")).href);
} finally { await rm(dir,{recursive:true,force:true}); }
