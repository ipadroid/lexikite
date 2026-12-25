import type { MetadataRoute } from 'next';
import { source } from '@/lib/source';
import { site } from '@/lib/site';

export const dynamic = 'force-static';

export default function sitemap(): MetadataRoute.Sitemap {
  return [{ url: site.url }, { url: new URL('/download/', site.url).href }, ...source.getPages().map((p) => ({ url: new URL(p.url, site.url).href }))];
}
