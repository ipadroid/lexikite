import { it, expect, vi } from "vitest";
import { Player, playbackRateForSpeed } from "./player";
it("only plays the newest request after delayed downloads", async () => {
  const play = vi.fn(async () => {}),
    pause = vi.fn();
  const factory = vi.fn(() => ({
    src: "",
    playbackRate: 1,
    onended: null,
    onerror: null,
    play,
    pause,
  }));
  const player = new Player(
    factory,
    () => "blob:test",
    () => {},
  );
  let finish!: (b: Blob) => void;
  const first = player.play(
    "first",
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  await player.play("second", async () => new Blob());
  finish(new Blob());
  expect(await first).toBe(false);
  expect(factory).toHaveBeenCalledTimes(1);
  expect(player.state.key).toBe("second");
  player.stop();
  expect(pause).toHaveBeenCalledOnce();
});
it("cancels a pending load and reports playback failures", async () => {
  const player = new Player(
    () => ({
      src: "",
      playbackRate: 1,
      onended: null,
      onerror: null,
      play: async () => {
        throw Error("blocked");
      },
      pause: () => {},
    }),
    () => "blob:test",
    () => {},
  );
  expect(await player.play("a", async () => new Blob())).toBe(false);
  expect(player.state.phase).toBe("failed");
  let finish!: (b: Blob) => void;
  const task = player.play(
    "b",
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  player.stop();
  finish(new Blob());
  expect(await task).toBe(false);
  expect(player.state.phase).toBe("idle");
});

it("records the stages of a successfully started recording without its text", async () => {
  const player = new Player(
    () => ({ src: "", playbackRate: 1, onended: null, onerror: null, play: async () => {}, pause: () => {} }),
    () => "blob:test",
    () => {},
  );
  const detail = { trigger: "shortcut", source: "cache" } as const;
  expect(await player.play("private text", async () => new Blob(), detail)).toBe(true);
  const samples = ["prepare", "start", "total"].map(stage => performance.getEntriesByName("wordy:audio:" + stage)[0] as PerformanceMeasure);
  expect(samples.map(sample => sample.detail)).toEqual([detail, detail, detail]);
  expect(samples[2].duration).toBeCloseTo(samples[0].duration + samples[1].duration);
});

it("方案 A：语速偏好映射倍率，播放时写入 playbackRate", async () => {
  expect(playbackRateForSpeed("slow")).toBe(0.7);
  expect(playbackRateForSpeed("normal")).toBe(1);
  const audios: Array<{ playbackRate: number; play: () => Promise<void> }> = [];
  const player = new Player(
    () => {
      const audio = { src: "", onended: null, onerror: null, playbackRate: 1, play: async () => {}, pause: () => {} };
      audios.push(audio);
      return audio;
    },
    () => "blob:test",
    () => {},
  );
  expect(await player.play("slow", async () => new Blob(), undefined, playbackRateForSpeed("slow"))).toBe(true);
  expect(audios[0].playbackRate).toBe(0.7);
  expect(await player.play("normal", async () => new Blob(), undefined, playbackRateForSpeed("normal"))).toBe(true);
  expect(audios[1].playbackRate).toBe(1);
  player.stop();
});
