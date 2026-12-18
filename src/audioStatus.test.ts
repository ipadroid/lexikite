import { expect, it } from "vitest";
import { friendlyAudioStatus } from "./audioStatus";

it("maps student-friendly audio states", () => {
  expect(friendlyAudioStatus({ phase: "failed" })).toBe("暂时无法播放，点此重试");
  expect(friendlyAudioStatus({ resourceError: "boom" })).toBe("暂时无法播放，点此重试");
  expect(friendlyAudioStatus({ mediaStatus: "failed" })).toBe("暂时无法播放，点此重试");
  expect(friendlyAudioStatus({ mediaStatus: "interrupted" })).toBe("暂时无法播放，点此重试");
  expect(friendlyAudioStatus({ phase: "playing" })).toBe("正在播放");
  expect(friendlyAudioStatus({ phase: "loading" })).toBe("正在准备语音…");
  expect(friendlyAudioStatus({ downloading: true })).toBe("正在准备语音…");
  expect(friendlyAudioStatus({ mediaStatus: "queued" })).toBe("正在准备语音…");
  expect(friendlyAudioStatus({ mediaStatus: "generating" })).toBe("正在准备语音…");
  expect(friendlyAudioStatus({ cached: true })).toBe("可以播放");
  expect(friendlyAudioStatus({ mediaStatus: "ready" })).toBe("可以播放");
  expect(friendlyAudioStatus({})).toBe("点击播放");
  expect(friendlyAudioStatus({ phase: "idle" })).toBe("点击播放");
});

it("prefers failure and offline guidance over generic ready hints", () => {
  expect(friendlyAudioStatus({ phase: "failed", cached: true })).toBe("暂时无法播放，点此重试");
  expect(friendlyAudioStatus({ offline: true })).toBe("联网后可播放");
  expect(friendlyAudioStatus({ offline: true, cached: true })).toBe("可以播放");
  expect(friendlyAudioStatus({ offline: true, fallbackURL: "/x.wav" })).toBe("可以播放");
  expect(friendlyAudioStatus({ offline: true, phase: "playing" })).toBe("正在播放");
});
