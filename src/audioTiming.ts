const prefix = "wordy:audio:";

// Keep the latest sample of each stage in the browser's Performance timeline.
export function measureAudio(stage: string, start: number, detail?: object, end = performance.now()) {
  const name = prefix + stage;
  try {
    performance.clearMeasures(name);
    performance.measure(name, { start, end, detail });
  } catch {
    // Keep playback available when User Timing options are unsupported.
  }
}
