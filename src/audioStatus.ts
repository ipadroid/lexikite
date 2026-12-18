// 学生侧友好音频状态（纯函数）。管理端技术状态仍由 resourceLabel 等原逻辑生成，逐字不变。
export type FriendlyAudioStatusInput = {
  phase?: string;
  resourceError?: string;
  mediaStatus?: string;
  downloading?: boolean;
  cached?: boolean;
  fallbackURL?: string;
  offline?: boolean;
};

export function friendlyAudioStatus(input: FriendlyAudioStatusInput): string {
  const { phase, resourceError, mediaStatus, downloading, cached, fallbackURL, offline } = input;
  if (
    phase === "failed" ||
    !!resourceError ||
    mediaStatus === "failed" ||
    mediaStatus === "interrupted"
  ) {
    return "暂时无法播放，点此重试";
  }
  if (phase === "playing") return "正在播放";
  if (offline && !cached && !fallbackURL) return "联网后可播放";
  if (
    phase === "loading" ||
    downloading ||
    mediaStatus === "queued" ||
    mediaStatus === "generating"
  ) {
    return "正在准备语音…";
  }
  if (cached || fallbackURL || mediaStatus === "ready") return "可以播放";
  return "点击播放";
}
