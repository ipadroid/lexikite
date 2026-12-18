import { measureAudio } from "./audioTiming";
import type { Speed } from "./types";

// 方案 A：慢速不再是独立音频，改由播放器 playbackRate 调速（浏览器默认保音调）。
export const playbackRateForSpeed = (speed: Speed): number => (speed === "slow" ? 0.7 : 1);

export type PlaybackTrigger = "button" | "shortcut" | "reveal" | "practice";

export type Playback = {
  key: string;
  phase: "idle" | "loading" | "playing" | "failed";
  error?: string;
};
type AudioLike = {
  src: string;
  playbackRate: number;
  onended: (() => void) | null;
  onerror: (() => void) | null;
  play(): Promise<void>;
  pause(): void;
};
export class Player {
  private sequence = 0;
  private audio?: AudioLike;
  private url?: string;
  private listeners = new Set<() => void>();
  state: Playback = { key: "", phase: "idle" };
  constructor(
    private makeAudio: (url: string) => AudioLike = (url) =>
      new Audio(url) as unknown as AudioLike,
    private createURL = (blob: Blob) => URL.createObjectURL(blob),
    private revokeURL = (url: string) => URL.revokeObjectURL(url),
  ) {}
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };
  snapshot = () => this.state;
  private update(value: Playback) {
    this.state = value;
    this.listeners.forEach((listener) => listener());
  }
  stop = () => {
    this.sequence++;
    if (this.audio) {
      this.audio.onended = null;
      this.audio.onerror = null;
      this.audio.pause();
      this.audio.src = "";
      this.audio = undefined;
    }
    if (this.url) {
      this.revokeURL(this.url);
      this.url = undefined;
    }
    this.update({ key: "", phase: "idle" });
  };
  async play(
    key: string,
    load: () => Promise<Blob | string>,
    timing?: { trigger: PlaybackTrigger; source: "cache" | "server" | "resolve" },
    playbackRate = 1,
  ): Promise<boolean> {
    const started = performance.now();
    this.stop();
    const sequence = this.sequence;
    this.update({ key, phase: "loading" });
    try {
      const source = await load();
      if (sequence !== this.sequence) return false;
      const prepared = performance.now();
      if (typeof source !== "string") this.url = this.createURL(source);
      const audio = this.makeAudio(typeof source === "string" ? source : this.url!);
      audio.playbackRate = playbackRate;
      this.audio = audio;
      audio.onended = () => {
        if (sequence === this.sequence) this.stop();
      };
      audio.onerror = () => {
        if (sequence === this.sequence) {
          this.stop();
          this.update({
            key,
            phase: "failed",
            error: "录音播放失败，请重新下载或检查浏览器声音权限",
          });
        }
      };
      await audio.play();
      if (sequence !== this.sequence) return false;
      if (timing) {
        const playing = performance.now();
        measureAudio("prepare", started, timing, prepared);
        measureAudio("start", prepared, timing, playing);
        measureAudio("total", started, timing, playing);
      }
      this.update({ key, phase: "playing" });
      return true;
    } catch (error) {
      if (sequence !== this.sequence) return false;
      this.stop();
      this.update({
        key,
        phase: "failed",
        error: error instanceof Error && error.name === "NotAllowedError"
          ? "浏览器限制了自动播放，请点击小喇叭播放"
          : error instanceof Error ? error.message : "播放失败",
      });
      return false;
    }
  }
}
export const player = new Player();

