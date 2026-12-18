import { afterEach, describe, expect, it, vi } from "vitest";
import { applyFamilyBackup, previewFamilyBackup } from "./familyBackupApi";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("familyBackupApi", () => {
  it("preview posts the zip file and returns the token", async () => {
    const file = new File(["zip-bytes"], "wordy.zip", { type: "application/zip" });
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          token: "tok-1",
          digest: "abc",
          format: "wordy-family",
          version: 2,
          exportedAt: "2026-12-10T00:00:00Z",
          timezone: "Asia/Shanghai",
          expiresAt: "2026-12-10T00:10:00Z",
          counts: { learners: 1 },
          conflicts: {},
          blockingConflicts: 0,
          nonMigratable: 0,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    const preview = await previewFamilyBackup(file);
    expect(preview.token).toBe("tok-1");
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/restore/v2/preview");
    expect(init.method).toBe("POST");
    expect(init.body).toBe(file);
  });

  it("apply sends the restore token header", async () => {
    const file = new File(["zip-bytes"], "wordy.zip", { type: "application/zip" });
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ status: "已恢复到当前账号", digest: "abc", counts: {} }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    await applyFamilyBackup(file, "tok-1");
    const [, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(new Headers(init.headers).get("X-Backup-Restore-Token")).toBe("tok-1");
  });

  it("surfaces server error text", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("恢复令牌已过期，请重新预览备份", { status: 410 })));
    await expect(previewFamilyBackup(new File(["x"], "x.zip"))).rejects.toThrow("恢复令牌已过期");
  });
});
