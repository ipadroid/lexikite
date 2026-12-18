import { useCallback, useEffect, useSyncExternalStore } from "react";
import { all, api, post, put, remove, accountID } from "./db";
import { measureAudio } from "./audioTiming";
import type { Media, Speed } from "./types";

export type Resource = {
  media?: Media;
  cached: boolean;
  fallbackURL?: string;
  downloading: boolean;
  percent: number;
  error?: string;
};
type StoredMedia = Media & { fallbackURL?: string };
const cacheName = () => "wordy-recordings-v3-" + accountID();
const resources = new Map<string, Resource>();
const flights = new Map<string, { ready: Promise<Media>; done: Promise<Media> }>();
const listeners = new Map<string, Set<() => void>>();
const offlineListeners = new Set<() => void>();
let offlineRevision = 0;
const empty: Resource = { cached: false, downloading: false, percent: 0 };
export const normalizeRecordingText = (text: string) => text.trim().replace(/\s+/g, " ");
// 方案 A：资源维度恒正常速。speed 入参（播放偏好）保留既有签名，内部归一——
// 资源键、请求体与缓存条目匹配一律只认 normal 条目；慢速仅是播放偏好（0.7 倍），
// 由 player.playbackRate 实现（见 player.ts playbackRateForSpeed）。
export const canonicalSpeed = (_speed: Speed): Speed => "normal";
export const resourceKey = (text: string, speed: Speed) =>
  accountID() + ":" + canonicalSpeed(speed) + ":" + normalizeRecordingText(text);
// 音频库列表过滤：存量慢速记录/文件一律保留（不删任何记录），仅不在可见列表展示。
export const isVisibleLibraryMedia = (media: Media) => media.speed !== "slow";
export const visibleLibraryMedia = (items: Media[]) => items.filter(isVisibleLibraryMedia);
export const hasOfflineRecording = (resource: Resource) => resource.cached || !!resource.fallbackURL;
function subscribeOffline(listener: () => void) {
  offlineListeners.add(listener);
  return () => { offlineListeners.delete(listener); };
}
export function useOfflineRecordingRevision() {
  return useSyncExternalStore(subscribeOffline, () => offlineRevision);
}
function publish(key: string, value: Partial<Resource>) {
  const previous = resources.get(key) ?? empty;
  const next = { ...previous, ...value };
  resources.set(key, next);
  if (hasOfflineRecording(previous) !== hasOfflineRecording(next)) {
    offlineRevision++;
    offlineListeners.forEach(listener => listener());
  }
  listeners.get(key)?.forEach(listener => listener());
}
export function useResource(text: string, speed: Speed) {
  const key = resourceKey(text, speed);
  return useSyncExternalStore(
    useCallback(listener => {
      const subscribers = listeners.get(key) ?? new Set();
      subscribers.add(listener);
      listeners.set(key, subscribers);
      return () => {
        subscribers.delete(listener);
        if (!subscribers.size) listeners.delete(key);
      };
    }, [key]),
    () => resources.get(key) ?? empty,
  );
}
export function getResource(text: string, speed: Speed) {
  return resources.get(resourceKey(text, speed)) ?? empty;
}
export function resourceLabel(resource: Resource) {
  if (resource.downloading) return "正在下载 " + resource.percent + "%";
  if (resource.error) return resource.error;
  if (resource.cached) return "已下载 · 可离线播放";
  if (resource.fallbackURL) return "WAV 已下载 · 可更新为 MP3";
  if (resource.media?.status === "queued") return "等待生成整段录音…";
  if (resource.media?.status === "generating") return "正在生成整段录音…";
  if (resource.media?.status === "ready") return (resource.media.format === "mp3" ? "服务器已准备 MP3" : "服务器已准备 WAV") + " · 浏览器未下载";
  if (resource.media?.status === "failed" || resource.media?.status === "interrupted")
    return resource.media.error || "准备失败，请重试";
  return "音频未准备";
}
function assertAccount(account: string) {
  if (account !== accountID()) throw new Error("账号已切换");
}
async function acceptMedia(media: StoredMedia, account = accountID(), preserveUpload = false) {
  // 存量慢速条目不在前端资源表发布/展示（记录本身在服务端与本地库保留，不删除）。
  if (!isVisibleLibraryMedia(media)) return;
  assertAccount(account);
  const key = resourceKey(media.text, media.speed);
  const cache = await caches.open(cacheName());
  let cached = Boolean(media.url && (await cache.match(media.url)));
  const resource = resources.get(key);
  const previous = resource?.media;
  // A migrated shared URL can reuse an already verified, identical offline recording.
  if (!cached && media.url && previous?.url && media.sha256 && previous.sha256 === media.sha256 && previous.bytes === media.bytes) {
    const response = await cache.match(previous.url);
    if (response) {
      await cache.put(media.url, response);
      cached = true;
    }
  }
  let fallbackURL = media.fallbackURL;
  // The same shared resource can switch from WAV to MP3 while its WAV is offline.
  if (media.format === "mp3" && previous?.id === media.id) {
    fallbackURL ??= resource?.fallbackURL ?? (previous.format !== "mp3" ? previous.url : undefined);
  }
  if (cached || media.format !== "mp3" || (fallbackURL && !(await cache.match(fallbackURL)))) fallbackURL = undefined;
  const stored: StoredMedia = { ...media, fallbackURL };
  assertAccount(account);
  const uploaded = () => preserveUpload && media.source !== "upload" && resources.get(key)?.media?.source === "upload";
  if (uploaded()) return;
  await put("media", stored);
  assertAccount(account);
  if (!uploaded()) publish(key, { media, cached, fallbackURL, error: undefined });
}
let initialization: { account: string; done: Promise<void> } | undefined;
export function initializeMedia() {
  const account = accountID();
  if (initialization?.account !== account) {
    initialization = { account, done: (async () => {
      for (const media of await all<StoredMedia>("media")) await acceptMedia(media, account);
    })() };
  }
  return initialization.done;
}
export async function refreshMedia() {
  const account = accountID();
  await initializeMedia();
  assertAccount(account);
  const current = visibleLibraryMedia(await api<Media[]>("/media"));
  for (const media of current) await acceptMedia(media, account);
  assertAccount(account);
  const byKey = new Map(current.map(media => [resourceKey(media.text, media.speed), media]));
  for (const old of await all<Media>("media")) {
    // 存量慢速本地条目保留元数据但永不展示，不参与替换清理。
    if (!isVisibleLibraryMedia(old)) continue;
    assertAccount(account);
    const replacement = byKey.get(resourceKey(old.text, old.speed));
    if (!replacement || old.id === replacement.id) continue;
    await remove("media", old.id);
    assertAccount(account);
    if (old.url && old.url !== replacement.url && getResource(old.text, old.speed).cached) {
      await (await caches.open(cacheName())).delete(old.url);
    }
  }
}
async function download(media: Media, account = accountID()) {
  assertAccount(account);
  if (!media.url || !media.sha256 || !media.bytes)
    throw new Error("音频资源信息不完整");
  const key = resourceKey(media.text, media.speed);
  const cache = await caches.open(cacheName());
  if (await cache.match(media.url)) {
    await finishDownload(media, cache, account);
    return;
  }
  publish(key, { downloading: true, percent: 0 });
  try {
    const requested = performance.now();
    const response = await fetch(media.url, {
      signal: AbortSignal.timeout(60000),
    });
    const type = media.format === "mp3" ? "audio/mpeg" : "audio/wav";
    if (
      !response.ok ||
      !response.body ||
      response.headers.get("Content-Type")?.split(";")[0].trim().toLowerCase() !== type
    )
      throw new Error("下载失败，请重试");
    const reader = response.body.getReader();
    const parts: Uint8Array[] = [];
    let loaded = 0;
    while (true) {
      const next = await reader.read();
      if (next.done) break;
      loaded += next.value.byteLength;
      if (loaded > media.bytes) {
        await reader.cancel();
        throw new Error("音频文件大小不符");
      }
      parts.push(next.value);
      publish(key, {
        percent: Math.min(99, Math.floor((loaded / media.bytes) * 100)),
      });
    }
    const downloaded = performance.now();
    const bytes = new Uint8Array(loaded);
    let offset = 0;
    for (const part of parts) {
      bytes.set(part, offset);
      offset += part.byteLength;
    }
    const digest = Array.from(
      new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)),
    )
      .map((value) => value.toString(16).padStart(2, "0"))
      .join("");
    if (loaded !== media.bytes || digest !== media.sha256)
      throw new Error("音频校验失败，请重试");
    const verified = performance.now();
    assertAccount(account);
    await cache.put(
      media.url,
      new Response(bytes, {
        headers: {
          "Content-Type": type,
          "Content-Length": String(loaded),
        },
      }),
    );
    await finishDownload(media, cache, account);
    measureAudio("download", requested, { bytes: loaded }, downloaded);
    measureAudio("verify", downloaded, { bytes: loaded }, verified);
    measureAudio("cache-write", verified, { bytes: loaded });
  } finally {
    publish(key, { downloading: false });
  }
}
async function finishDownload(media: Media, cache: Cache, account: string) {
  assertAccount(account);
  const key = resourceKey(media.text, media.speed);
  const current = getResource(media.text, media.speed);
  if (current.media?.url === media.url) {
    if (current.fallbackURL && current.fallbackURL !== media.url) {
      await cache.delete(current.fallbackURL);
      await acceptMedia(media, account);
    }
    publish(key, { cached: true, percent: 100 });
  } else if (current.media?.id === media.id && current.media.format === "mp3" && media.format !== "mp3") {
    await acceptMedia({ ...current.media, fallbackURL: media.url }, account);
  }
}
function audioFlight(text: string, speed: Speed, retry: boolean, path: string) {
  const account = accountID();
  const key = resourceKey(text, speed);
  const existing = flights.get(key);
  if (existing) return existing;

  const ready = (async () => {
    await initializeMedia();
    assertAccount(account);
    publish(key, { error: undefined });
    const resource = getResource(text, speed);
    let media = resource.media;
    if (media?.url && resource.cached) {
      const cache = await caches.open(cacheName());
      if (await cache.match(media.url)) return media;
      publish(key, { cached: false });
    }
    if (retry || !media || media.status !== "ready") {
      assertAccount(account);
      const resolving = performance.now();
      media = await post<Media>(path + "/resolve", { text, speed: canonicalSpeed(speed), retry });
      await acceptMedia(media, account, true);
      media = getResource(text, speed).media ?? media;
      const polled = media.status === "queued" || media.status === "generating";
      const deadline = Date.now() + 180000;
      while (media.status === "queued" || media.status === "generating") {
        if (Date.now() > deadline) throw new Error("准备时间较长，请稍后重试查看进度");
        await new Promise(resolve => setTimeout(resolve, 700));
        assertAccount(account);
        media = await api<Media>(path + "/" + media.id);
        await acceptMedia(media, account, true);
        media = getResource(text, speed).media ?? media;
      }
      measureAudio(polled ? "generate-wait" : "resolve", resolving);
    }
    if (media.status === "failed" || media.status === "interrupted")
      throw new Error(media.error || "生成失败，请重试");
    return media;
  })();
  const done = ready.then(async media => {
    await download(media, account);
    return media;
  }).catch(error => {
    publish(key, { error: error instanceof Error ? error.message : "音频准备失败", downloading: false });
    throw error;
  }).finally(() => flights.delete(key));
  const flight = { ready, done };
  flights.set(key, flight);
  return flight;
}

export function prepareAudio(text: string, speed: Speed, retry = false, path = "/media") {
  return audioFlight(text, speed, retry, path).done;
}

export async function playbackSource(text: string, speed: Speed, path = "/media") {
  const account = accountID();
  const cache = await caches.open(cacheName());
  assertAccount(account);
  const resource = getResource(text, speed);
  const flight = audioFlight(text, speed, resource.media?.status !== "ready" || !!resource.error, path);
  void flight.done.catch(() => {});
  try {
    const media = await flight.ready;
    assertAccount(account);
    if (!media.url) throw new Error("音频资源信息不完整");
    const response = await cache.match(media.url);
    assertAccount(account);
    return response ? response.blob() : (await offlineFallback(text, speed, account)) ?? media.url;
  } catch (error) {
    const fallback = await offlineFallback(text, speed, account);
    if (fallback) return fallback;
    throw error;
  }
}

export async function offlineFallback(text: string, speed: Speed, account = accountID()) {
  assertAccount(account);
  const resource = getResource(text, speed);
  const url = resource.cached ? resource.media?.url : resource.fallbackURL;
  if (!url) return undefined;
  const response = await (await caches.open(cacheName())).match(url);
  assertAccount(account);
  return response?.blob();
}

const bufferQueue = new Map<string, { owners: Set<symbol>; run: () => Promise<Media> }>();
const buffering = new Set<string>();

function drainBufferQueue() {
  for (const [key, item] of bufferQueue) {
    if (buffering.size >= 2) return;
    bufferQueue.delete(key);
    buffering.add(key);
    void item.run().catch(() => {}).finally(() => {
      buffering.delete(key);
      drainBufferQueue();
    });
  }
}

export function bufferVisibleAudio(texts: Array<string | undefined>, speed: Speed) {
  const account = accountID();
  const owner = Symbol();
  for (const raw of texts) {
    const text = normalizeRecordingText(raw ?? "");
    if (!text || [...text].length > 300) continue;
    const key = resourceKey(text, speed);
    if (buffering.has(key)) continue;
    const item = bufferQueue.get(key) ?? {
      owners: new Set<symbol>(),
      run: async () => {
        assertAccount(account);
        return prepareAudio(text, speed);
      },
    };
    item.owners.add(owner);
    bufferQueue.set(key, item);
  }
  drainBufferQueue();
  return () => {
    for (const [key, item] of bufferQueue) {
      item.owners.delete(owner);
      if (!item.owners.size) bufferQueue.delete(key);
    }
  };
}

export type MediaStatus = { status: "ready" | "missing"; media?: Media };

let prefetchFlight: { key: string; promise: Promise<Media | undefined> } | undefined;

/**
 * 下一张预取：仅查询服务端已就绪（ready）音频并下载到缓存，不触发任何合成任务。
 * 未就绪/SaveData/已有其他预取在途时立即返回 undefined；账号切换后结果不落到新账号。
 * 调用点迁移（StudyDeck 下一张）留待 R07/R08，本批只提供该能力。
 */
export function prefetchReadyAudio(
  text: string,
  speed: Speed,
  path = "/media",
): Promise<Media | undefined> {
  const normalized = normalizeRecordingText(text);
  if (!normalized || [...normalized].length > 300) return Promise.resolve(undefined);
  const connection = typeof navigator !== "undefined"
    ? (navigator as Navigator & { connection?: { saveData?: boolean } }).connection
    : undefined;
  if (connection?.saveData) return Promise.resolve(undefined);
  const key = resourceKey(normalized, speed);
  if (prefetchFlight) {
    return prefetchFlight.key === key ? prefetchFlight.promise : Promise.resolve(undefined);
  }
  const account = accountID();
  let promise: Promise<Media | undefined>;
  promise = (async () => {
    try {
      await initializeMedia();
      assertAccount(account);
      const resource = getResource(normalized, speed);
      if (resource.cached && resource.media?.url) return resource.media;
      const status = await api<MediaStatus>(
        path + "/status?" + new URLSearchParams({ text: normalized, speed: canonicalSpeed(speed) }),
      );
      assertAccount(account);
      if (status.status !== "ready" || !status.media?.url) return undefined;
      await acceptMedia(status.media, account);
      assertAccount(account);
      const accepted = getResource(normalized, speed);
      if (accepted.cached) return accepted.media ?? status.media;
      await download(status.media, account);
      assertAccount(account);
      return getResource(normalized, speed).media ?? status.media;
    } catch {
      return undefined;
    }
  })().finally(() => {
    if (prefetchFlight?.key === key) prefetchFlight = undefined;
  });
  prefetchFlight = { key, promise };
  return promise;
}

export function useVisibleAudio(speed: Speed, text?: string, example?: string) {
  const account = accountID();
  useEffect(() => bufferVisibleAudio([text, example], speed), [account, speed, text, example]);
}

export async function audioBlob(text: string, speed: Speed, path?: string) {
  const account = accountID();
  const cache = await caches.open(cacheName());
  assertAccount(account);
  try {
    const media = await prepareAudio(text, speed, true, path);
    assertAccount(account);
    const response = await cache.match(media.url!);
    if (!response) throw new Error("缓存已被清理，请重新下载");
    return response.blob();
  } catch (error) {
    assertAccount(account);
    const fallbackURL = getResource(text, speed).fallbackURL;
    const fallback = fallbackURL && await cache.match(fallbackURL);
    if (!fallback) throw error;
    publish(resourceKey(text, speed), { error: undefined });
    return fallback.blob();
  }
}
export async function uploadAudio(text: string, speed: Speed, file: File) {
  if (file.size > 10 * 1024 * 1024) throw new Error("录音文件不能超过 10 MB");
  const account = accountID();
  await initializeMedia();
  assertAccount(account);
  const previous = getResource(text, speed);
  const media = await api<Media>(
    "/media/upload?" + new URLSearchParams({ text, speed: canonicalSpeed(speed) }),
    {
      method: "POST",
      headers: { "Content-Type": file.type || "application/octet-stream" },
      body: file,
      signal: AbortSignal.timeout(30000),
    },
  );
  await download(media, account);
  await acceptMedia(media, account);
  assertAccount(account);
  const cache = await caches.open(cacheName());
  for (const url of [previous.media?.url, previous.fallbackURL]) {
    if (url && url !== media.url) await cache.delete(url);
  }
}
