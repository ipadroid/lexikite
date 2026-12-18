import { expect, it } from "vitest";
import { createServer } from "vite";
import { mkdtemp, mkdir, writeFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import config from "../vite.config";

it("never serves private deployment files through development URLs, raw imports or @fs", async () => {
  const root = await mkdtemp(join(tmpdir(), "wordy-dev-security-"));
  const privateFiles = ["data/wordy.db", "data/backups/private.db", "release/package.tar.gz", "bin/wordy-tts", "test-results/private.json", "scripts/private.py", ".env.local"];
  for (const file of privateFiles) {
    await mkdir(join(root, file, ".."), { recursive: true });
    await writeFile(join(root, file), "private-test-data");
  }
  await writeFile(join(root, "index.html"), "<html>public frontend</html>");
  const server = await createServer({ ...config, root, configFile: false, plugins: [], cacheDir: join(root, ".cache"),
    logLevel: "silent", server: { ...config.server, host: "127.0.0.1", port: 0, strictPort: false, hmr: false, watch: { ignored: ["**/*"] } } });
  try {
    await server.listen();
    const address = server.httpServer!.address();
    if (!address || typeof address === "string") throw new Error("Missing test server address");
    const base = `http://127.0.0.1:${address.port}`;
    for (const file of privateFiles) {
      for (const path of [`/${file}`, `/${file}?raw`, `/@fs${join(root, file)}`]) {
        const response = await fetch(base + path);
        expect(response.status, path).toBe(403);
        expect(await response.text()).not.toContain("private-test-data");
      }
    }
    expect((await fetch(base + "/")).status).toBe(200);
  } finally { await server.close(); await rm(root, { recursive: true, force: true }); }
}, 10000);
