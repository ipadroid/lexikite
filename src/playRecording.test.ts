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

let audios: Array<{ src: string; playbackRate: number }>;

async function recording(): Promise<Media> {
  const bytes = new TextEncoder().encode("recording");
  const hash = Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)))
    .map(v => v.toString(16).padStart(2, "0")).join("");
  return {
    id: "test", text: "apple", speed: "normal", voice: "Heart", source: "kokoro",
    status: "ready", url: "/api/media/test/file?rev=" + hash, bytes: bytes.length, sha256: hash,
  };
}

beforeEach(() => {
  vi.resetModules();
  mocks.account = "test";
  mocks.post.mockReset();
  mocks.api.mockReset();
  mocks.all.mockReset().mockResolvedValue([]);
  const entries = new Map<string, Response>();
  vi.stubGlobal("caches", {
    open: async () => ({
      match: async (url: string) => entries.get(url)?.clone(),
      put: async (url: string, response: Response) => { entries.set(url, response); },
      delete: async (url: string) => entries.delete(url),
    }),
  });
  vi.stubGlobal("fetch", vi.fn(async () => new Response("recording", { headers: { "Content-Type": "audio/wav" } })));
  audios = [];
  // player 默认工厂以 `new Audio(url)` 构造，stub 须为可构造的普通函数。
  const AudioStub = function (this: { src: string; playbackRate: number; onended: unknown; onerror: unknown; play: () => Promise<void>; pause: () => void }, src: string) {
    this.src = src;
    this.onended = null;
    this.onerror = null;
    this.playbackRate = 1;
    this.play = async () => {};
    this.pause = () => {};
    audios.push(this);
  };
  vi.stubGlobal("Audio", AudioStub);
});

it("playRecording 在慢速偏好下设 playbackRate=0.7、正常为 1（音频本体恒正常条目）", async () => {
  mocks.post.mockResolvedValue(await recording());
  const { playRecording } = await import("./playRecording");
  expect(await playRecording("apple", "slow", "button")).toBe(true);
  expect(audios.at(-1)?.playbackRate).toBe(0.7);
  // 请求体恒 normal（解析只取正常条目），倍率仅作用于播放端。
  expect(mocks.post.mock.calls[0]?.[1]).toMatchObject({ speed: "normal" });
  expect(await playRecording("apple", "normal", "button")).toBe(true);
  expect(audios.at(-1)?.playbackRate).toBe(1);
});
