import { beforeEach, expect, it, vi } from "vitest";
import type { Media } from "./types";
const mocks = vi.hoisted(() => ({
  account: "test",
  post: vi.fn(),
  put: vi.fn(async () => {}),
  all: vi.fn(async (): Promise<Media[]> => []),
  api: vi.fn(),
  remove: vi.fn(async () => {}),
}));
vi.mock("./db", async importOriginal => ({ ...await importOriginal<typeof import("./db")>(), ...mocks, accountID: () => mocks.account }));
let entries: Map<string, Response>;
let cacheEntries: Map<string, Map<string, Response>>;
beforeEach(() => {
  vi.resetModules();
  mocks.account = "test";
  entries = new Map();
  cacheEntries = new Map([["wordy-recordings-v3-test", entries]]);
  mocks.post.mockReset();
  mocks.api.mockReset();
  mocks.all.mockReset().mockResolvedValue([]);
  mocks.remove.mockClear();
  vi.stubGlobal("caches", {
    open: async (name: string) => {
      const recordings = cacheEntries.get(name) ?? new Map<string, Response>();
      cacheEntries.set(name, recordings);
      return {
        match: async (url: string) => recordings.get(url)?.clone(),
        put: async (url: string, response: Response) => { recordings.set(url, response); },
        delete: async (url: string) => recordings.delete(url),
      };
    },
  });
});
it("reuses an identical offline recording after its ID migrates to shared storage", async () => {
  const legacy = await recording();
  const shared: Media = { ...legacy, id: "shared", scope: "shared", url: "/api/media/shared/file?rev=" + legacy.sha256 };
  mocks.all.mockResolvedValue([legacy]);
  mocks.api.mockResolvedValue([shared]);
  entries.set(legacy.url!, new Response("recording", { headers: { "Content-Type": "audio/wav" } }));
  const fetcher = vi.fn(async () => { throw new Error("offline"); });
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  await m.refreshMedia();
  expect(m.getResource("apple", "normal").media?.id).toBe("shared");
  expect(m.getResource("apple", "normal").cached).toBe(true);
  expect(mocks.remove).toHaveBeenCalledWith("media", legacy.id);
  expect(entries.has(legacy.url!)).toBe(false);
  expect(await (await m.audioBlob("apple", "normal")).text()).toBe("recording");
  expect(fetcher).not.toHaveBeenCalled();
});
async function recording(content = "recording"): Promise<Media> {
  const bytes = new TextEncoder().encode(content);
  const hash = Array.from(
    new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)),
  )
    .map((v) => v.toString(16).padStart(2, "0"))
    .join("");
  return {
    id: "test",
    text: "apple",
    speed: "normal",
    voice: "Heart",
    source: "kokoro",
    status: "ready",
    url: "/api/media/test/file?rev=" + hash,
    bytes: bytes.length,
    sha256: hash,
  };
}
it("checks downloaded content and replays cached audio without network", async () => {
  const media = await recording();
  mocks.post.mockResolvedValue(media);
  const fetcher = vi.fn(
    async () =>
      new Response("recording", { headers: { "Content-Type": "audio/wav" } }),
  );
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  await Promise.all([
    m.prepareAudio("apple", "normal"),
    m.prepareAudio("apple", "normal"),
  ]);
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(mocks.post).toHaveBeenCalledTimes(1);
  fetcher.mockRejectedValue(Error("offline"));
  expect(await (await m.audioBlob("apple", "normal")).text()).toBe("recording");
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(m.getResource("apple", "normal").cached).toBe(true);
});
it("never marks corrupted or HTML downloads as offline ready", async () => {
  mocks.post.mockResolvedValue(await recording());
  vi.stubGlobal(
    "fetch",
    vi.fn(
      async () =>
        new Response("corrupted", { headers: { "Content-Type": "audio/wav" } }),
    ),
  );
  const m = await import("./media");
  await expect(m.prepareAudio("apple", "normal")).rejects.toThrow("校验失败");
  expect(m.getResource("apple", "normal").cached).toBe(false);
  expect(entries.size).toBe(0);
  vi.stubGlobal(
    "fetch",
    vi.fn(
      async () =>
        new Response("<html>error</html>", {
          headers: { "Content-Type": "text/html" },
        }),
    ),
  );
  await expect(m.prepareAudio("apple", "normal", true)).rejects.toThrow(
    "下载失败",
  );
});

it("removes a replaced cached upload only after the new version downloads", async () => {
  const old = await recording();
  const next = { ...old, url: "/api/media/test/file?rev=updated", source: "upload" };
  mocks.all.mockResolvedValue([old]);
  mocks.api.mockResolvedValue(next);
  entries.set(old.url!, new Response("recording"));
  const fetcher = vi.fn(async () => new Response("recording", { headers: { "Content-Type": "audio/wav" } }));
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  const file = new File(["recording"], "test.wav");
  fetcher.mockRejectedValueOnce(new Error("offline"));
  await expect(m.uploadAudio("apple", "normal", file)).rejects.toThrow("offline");
  expect(entries.has(old.url!)).toBe(true);
  await m.uploadAudio("apple", "normal", file);
  expect([...entries.keys()]).toEqual([next.url]);
  expect(m.getResource("apple", "normal").media?.url).toBe(next.url);
});

it("keeps the downloaded WAV until a same-ID MP3 revision has been verified", async () => {
  const wav = await recording();
  const mp3: Media = { ...await recording("compressed"), format: "mp3" };
  mocks.all.mockResolvedValue([wav]);
  mocks.api.mockResolvedValue([mp3]);
  mocks.post.mockResolvedValue(mp3);
  entries.set(wav.url!, new Response("recording", { headers: { "Content-Type": "audio/wav" } }));
  const fetcher = vi.fn(async () => new Response("compressed", { headers: { "Content-Type": "audio/mpeg" } }));
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  await m.refreshMedia();
  expect(m.getResource("apple", "normal").fallbackURL).toBe(wav.url);
  expect(m.hasOfflineRecording(m.getResource("apple", "normal"))).toBe(true);
  // 方案 A：慢速偏好归一命中正常条目（同键）。
  expect(m.hasOfflineRecording(m.getResource("apple", "slow"))).toBe(true);
  expect(mocks.put).toHaveBeenLastCalledWith("media", expect.objectContaining({ fallbackURL: wav.url }));
  fetcher.mockRejectedValueOnce(new Error("offline"));
  expect((await m.audioBlob("apple", "normal")).type).toBe("audio/wav");
  expect([...entries.keys()]).toEqual([wav.url]);
  const updated = await m.audioBlob("apple", "normal");
  expect(updated.type).toBe("audio/mpeg");
  expect(await updated.text()).toBe("compressed");
  expect([...entries.keys()]).toEqual([mp3.url]);
  expect(m.getResource("apple", "normal").fallbackURL).toBeUndefined();
});


it("buffers visible items silently, shares a playback flight and drops stale queued items", async () => {
  const media = await recording();
  mocks.post.mockImplementation(async (_path, input) => ({ ...media, text: input.text }));
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const fetcher = vi.fn(async () => {
    await gate;
    return new Response("recording", { headers: { "Content-Type": "audio/wav" } });
  });
  const audio = vi.fn();
  vi.stubGlobal("Audio", audio);
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  const leave = m.bufferVisibleAudio(["apple", "example", "stale"], "normal");
  await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(2));
  expect(audio).not.toHaveBeenCalled();
  expect(entries.size).toBe(0);
  // An explicit playback loader gets the authorized URL before download finishes.
  expect(await m.playbackSource("apple", "normal")).toBe(media.url);
  expect(mocks.post).toHaveBeenCalledTimes(2);
  leave();
  release();
  await vi.waitFor(() => expect(m.getResource("apple", "normal").cached).toBe(true));
  expect(mocks.post.mock.calls.map(([, input]) => input.text)).toEqual(["apple", "example"]);
  expect(await (await m.audioBlob("apple", "normal")).text()).toBe("recording");
  expect(audio).not.toHaveBeenCalled();
});

it("prefetchReadyAudio only downloads server-ready audio and never creates a synthesis task", async () => {
  const media = await recording();
  mocks.api.mockResolvedValue({ status: "missing" });
  const fetcher = vi.fn(async () => new Response("recording", { headers: { "Content-Type": "audio/wav" } }));
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  expect(await m.prefetchReadyAudio("apple", "normal")).toBeUndefined();
  expect(mocks.post).not.toHaveBeenCalled();
  expect(fetcher).not.toHaveBeenCalled();

  mocks.api.mockResolvedValue({ status: "ready", media });
  expect(await m.prefetchReadyAudio("apple", "normal")).toEqual(media);
  expect(mocks.post).not.toHaveBeenCalled();
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(m.getResource("apple", "normal").cached).toBe(true);
});

it("prefetchReadyAudio allows at most one prefetch in flight", async () => {
  const media = await recording();
  mocks.api.mockResolvedValue({ status: "ready", media });
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const fetcher = vi.fn(async () => {
    await gate;
    return new Response("recording", { headers: { "Content-Type": "audio/wav" } });
  });
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  const first = m.prefetchReadyAudio("apple", "normal");
  await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
  expect(await m.prefetchReadyAudio("banana", "normal")).toBeUndefined();
  release();
  expect(await first).toEqual(media);
});

it("never publishes an old account's in-flight upload recording to a new account", async () => {
  const privateMedia = { ...await recording(), scope: "personal" as const, source: "upload" };
  mocks.post.mockResolvedValue(privateMedia);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const fetcher = vi.fn(async () => {
    await gate;
    return new Response("recording", { headers: { "Content-Type": "audio/wav" } });
  });
  vi.stubGlobal("fetch", fetcher);
  const m = await import("./media");
  const download = m.prepareAudio("apple", "normal");
  const rejected = expect(download).rejects.toThrow("账号已切换");
  await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
  mocks.account = "second";
  expect(m.getResource("apple", "normal").media).toBeUndefined();
  release();
  await rejected;
  expect(await m.offlineFallback("apple", "normal")).toBeUndefined();
  expect(cacheEntries.get("wordy-recordings-v3-second")?.size ?? 0).toBe(0);
});

it("方案 A：慢速偏好归一——键、请求体、上传与状态查询恒正常速，慢速列表条目被过滤", async () => {
  const media = await recording();
  mocks.post.mockImplementation(async (_path: string, input: { text: string; speed: string }) => {
    expect(input.speed).toBe("normal");
    return { ...media, text: input.text };
  });
  vi.stubGlobal("fetch", vi.fn(async () => new Response("recording", { headers: { "Content-Type": "audio/wav" } })));
  const m = await import("./media");
  expect(m.resourceKey("apple", "slow")).toBe(m.resourceKey("apple", "normal"));
  // 任意偏好解析同一正常条目（一次飞行）。
  await m.prepareAudio("apple", "slow");
  expect(m.getResource("apple", "slow").media?.id).toBe(media.id);
  expect(m.getResource("apple", "normal").cached).toBe(true);
  expect(mocks.post).toHaveBeenCalledTimes(1);
  // 上传参数恒 normal（media-api 归一后后端亦恒 normal 键）。
  mocks.api.mockResolvedValue(media);
  await m.uploadAudio("apple", "slow", new File(["recording"], "t.wav"));
  expect(String(mocks.api.mock.calls.at(-1)?.[0])).toContain("speed=normal");
  // 预取状态查询恒 normal、不触发合成。
  mocks.post.mockClear();
  mocks.api.mockResolvedValue({ status: "missing" });
  expect(await m.prefetchReadyAudio("banana", "slow")).toBeUndefined();
  expect(String(mocks.api.mock.calls.at(-1)?.[0])).toContain("speed=normal");
  expect(mocks.post).not.toHaveBeenCalled();
  // 纯逻辑：存量慢速条目从音频库可见列表过滤（记录与文件本身不动）。
  const slowMedia: Media = { ...media, id: "slow-one", speed: "slow" };
  expect(m.visibleLibraryMedia([media, slowMedia])).toEqual([media]);
  expect(m.isVisibleLibraryMedia(slowMedia)).toBe(false);
  expect(m.isVisibleLibraryMedia(media)).toBe(true);
});

it("MediaBatch 仅提供正常速选项（纯逻辑常量断言，无组件渲染基建）", async () => {
  const { mediaBatchSpeeds } = await import("./MediaBatch");
  expect(mediaBatchSpeeds).toEqual(["normal"]);
  expect(mediaBatchSpeeds).not.toContain("slow");
});
