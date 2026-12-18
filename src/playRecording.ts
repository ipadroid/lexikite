import { playbackSource, getResource, resourceKey } from "./media";
import { player, playbackRateForSpeed, type PlaybackTrigger } from "./player";
import type { Speed } from "./types";

export function playRecording(text: string, speed: Speed, trigger: PlaybackTrigger, mediaPath?: string) {
  const resource = getResource(text, speed);
  const source = resource.cached ? "cache" : resource.media?.status === "ready" ? "server" : "resolve";
  // 唯一落率点：全部播放调用方都经 playRecording，speed 偏好在此映射 playbackRate
  // （慢速 0.7、正常 1）；音频资源本身经 media 层恒取正常条目。
  return player.play(resourceKey(text, speed), () => playbackSource(text, speed, mediaPath), { trigger, source }, playbackRateForSpeed(speed));
}
