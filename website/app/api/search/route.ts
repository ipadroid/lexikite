import { source } from '@/lib/source';
import { createFromSource } from 'fumadocs-core/search/server';

/**
 * The search index is exported as a static file rather than served by a
 * handler: the site is a static export with no server at runtime, and the
 * browser searches the exported index itself (components/search.tsx).
 */
export const dynamic = 'force-static';

export const { staticGET: GET } = createFromSource(source);
