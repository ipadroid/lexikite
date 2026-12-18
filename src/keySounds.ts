import { player } from "./player";

export type KeySound = "off" | "blue" | "brown";
const keySoundKey = "wordy-key-sound";
const soundURL = {
  blue: new URL("./sounds/cherry-mx-blue.wav", import.meta.url).href,
  brown: new URL("./sounds/cherry-mx-brown.wav", import.meta.url).href,
};

type Axis = Exclude<KeySound, "off">;
const buffers = new Map<Axis, AudioBuffer>();
const loading = new Map<Axis, Promise<void>>();
const active = new Set<AudioBufferSourceNode>();
let audio: { context: AudioContext; gain: GainNode } | undefined;

export function readKeySound(): KeySound {
  const saved = localStorage.getItem(keySoundKey);
  return saved === "blue" || saved === "brown" ? saved : "off";
}

export function setKeySound(sound: KeySound) {
  localStorage.setItem(keySoundKey, sound);
  stopKeys();
  prepareKeySound(sound);
}

function loadBuffer(context: AudioContext, sound: Axis) {
  if (!buffers.has(sound) && !loading.has(sound)) {
    const request = fetch(soundURL[sound])
      .then(response => {
        if (!response.ok) throw new Error("Key sound unavailable");
        return response.arrayBuffer();
      })
      .then(bytes => context.decodeAudioData(bytes))
      .then(buffer => { buffers.set(sound, buffer); })
      .catch(() => {})
      .finally(() => { loading.delete(sound); });
    loading.set(sound, request);
  }
}

export function prepareKeySound(sound: KeySound) {
  if (sound === "off" || typeof AudioContext === "undefined") return;
  if (!audio) {
    const context = new AudioContext({ latencyHint: "interactive" });
    const gain = context.createGain();
    gain.gain.value = 0.28;
    gain.connect(context.destination);
    audio = { context, gain };
  }
  const { context } = audio;
  if (context.state !== "running") void context.resume().catch(() => {});
  loadBuffer(context, sound);
}

function speechActive() {
  const { phase } = player.snapshot();
  return phase === "loading" || phase === "playing";
}

function stopKeys() {
  for (const source of active) source.stop();
  active.clear();
}

player.subscribe(() => {
  if (speechActive()) stopKeys();
});

export function playKeySound(sound: KeySound, event: Event) {
  const input = event as InputEvent;
  if (sound === "off" || input.inputType !== "insertText" || input.isComposing || !input.data || speechActive()) return;
  const buffer = buffers.get(sound);
  if (!audio || !buffer) return;
  const { context, gain } = audio;
  if (context.state !== "running") {
    void context.resume().catch(() => {});
    return;
  }
  if (active.size >= 4) return;
  const source = context.createBufferSource();
  source.buffer = buffer;
  source.connect(gain);
  active.add(source);
  source.onended = () => {
    active.delete(source);
    source.disconnect();
  };
  source.start();
}
