const releaseRoot = 'https://github.com/ipadroid/lexikite/releases';
export const releasesUrl = releaseRoot;
export const latestReleaseAPI = 'https://api.github.com/repos/ipadroid/lexikite/releases/latest';

export type Release = {
  tag: string;
  date: string | null;
  url: string;
  assets: { name: string; url: string }[];
};

function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null;
}

export function parseLatestRelease(value: unknown): Release | null {
  const data = record(value);
  if (!data || data.draft !== false || data.prerelease !== false ||
      typeof data.tag_name !== 'string' || !/^v\d+\.\d+\.\d+$/.test(data.tag_name)) return null;
  const tag = data.tag_name;
  const date = typeof data.published_at === 'string' && Number.isFinite(Date.parse(data.published_at))
    ? new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeZone: 'UTC' }).format(new Date(data.published_at))
    : null;
  const assets: Release['assets'] = [];
  if (Array.isArray(data.assets)) {
    for (const item of data.assets) {
      const asset = record(item);
      if (!asset || typeof asset.name !== 'string' || !/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(asset.name)) continue;
      const url = releaseRoot + '/download/' + tag + '/' + asset.name;
      if (asset.browser_download_url !== url) continue;
      assets.push({ name: asset.name, url });
    }
  }
  return { tag, date, url: releaseRoot + '/tag/' + tag, assets };
}
