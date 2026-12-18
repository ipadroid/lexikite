import { useId, useSyncExternalStore } from "react";
import { Download, LoaderCircle, Square, Volume2 } from "lucide-react";
import {
  prepareAudio,
  resourceKey,
  resourceLabel,
  useResource,
} from "./media";
import { player, type Playback } from "./player";
import { playRecording } from "./playRecording";
import { friendlyAudioStatus } from "./audioStatus";
import type { Speed } from "./types";

const idle: Playback = { key: "", phase: "idle" };

export function AudioControl({
  text,
  speed,
  label = "播放",
  onPlayed,
  compact = false,
  admin = false,
  variant = "default",
  audience = "manager",
  shortcut,
}: {
  text: string;
  speed: Speed;
  label?: string;
  onPlayed?: () => void;
  compact?: boolean;
  admin?: boolean;
  variant?: "default" | "inline" | "icon";
  // 受众：默认 manager 保持现有技术状态逐字不变；student 显示友好状态（调用点迁移留 R07/R08）。
  audience?: "student" | "manager";
  shortcut?: string;
}) {
  const statusID = useId();
  const mediaPath = admin ? "/admin/media" : undefined;
  const resource = useResource(text, speed);
  const key = resourceKey(text, speed);
  const playback = useSyncExternalStore(player.subscribe, () => {
    const current = player.snapshot();
    return current.key === key ? current : idle;
  });
  const active =
    playback.key === key && ["loading", "playing"].includes(playback.phase);
  const failed = playback.key === key && playback.phase === "failed";
  const inline = variant !== "default";
  const technicalStatus =
    playback.key === key && playback.phase === "failed"
      ? playback.error
      : active
        ? playback.phase === "loading"
          ? "正在准备播放… " + resourceLabel(resource)
          : "正在播放 · " + (resource.media?.voice || "Heart")
        : resourceLabel(resource);
  const friendlyStatus = friendlyAudioStatus({
    phase: playback.key === key ? playback.phase : undefined,
    resourceError: resource.error,
    mediaStatus: resource.media?.status,
    downloading: resource.downloading,
    cached: resource.cached,
    fallbackURL: resource.fallbackURL,
    offline: typeof navigator !== "undefined" && navigator.onLine === false,
  });
  const status = audience === "student" ? friendlyStatus : technicalStatus;
  if (!text.trim()) return null;
  return (
    <div className={`audio-control${inline ? " audio-control-inline" : ""}${variant === "icon" ? " audio-control-icon" : ""}${failed ? " has-error" : ""}`}>
      <div className="audio-buttons">
        <button
          type="button"
          className="play-button"
          onClick={() => {
            if (active) {
              player.stop();
              return;
            }
            void playRecording(text, speed, "button", mediaPath)
              .then((played) => {
                if (played) onPlayed?.();
              });
          }}
          aria-label={active ? "停止播放" : label}
          aria-describedby={statusID}
          aria-keyshortcuts={shortcut}
          aria-busy={active && playback.phase === "loading"}
          title={inline ? status : undefined}
        >
          {active ? (
            playback.phase === "loading" ? (
              <LoaderCircle size={17} className="spin" />
            ) : (
              <Square size={16} />
            )
          ) : (
            <Volume2 size={17} />
          )}
          {variant !== "icon" && (active ? inline && playback.phase === "loading" ? "准备中" : "停止" : label)}
        </button>
        {!resource.cached && !compact && !inline && audience !== "student" && (
          <button
            type="button"
            className="quiet-button"
            disabled={
              !resource.error && (resource.downloading ||
              resource.media?.status === "queued" ||
              resource.media?.status === "generating")
            }
            onClick={() => {
              void prepareAudio(text, speed, true, mediaPath).catch(() => {});
            }}
          >
            <Download size={15} />
            {resource.error || resource.media?.status === "failed" || resource.media?.status === "interrupted"
              ? "重试"
              : "准备并下载"}
          </button>
        )}
      </div>
      <small id={statusID} role="status" title={status} className={`${resource.cached ? "ready-text" : "muted"}${inline ? " audio-inline-status" : ""}${audience === "student" ? " audio-friendly-status" : ""}`}>
        {status}
      </small>
    </div>
  );
}
