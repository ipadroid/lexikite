import { createMDX } from 'fumadocs-mdx/next';

const withMDX = createMDX();

/**
 * The site is exported as static HTML and uploaded to Cloudflare Pages, so it
 * has no server at runtime: every route must be prerendered at build time.
 * `images.unoptimized` is required because the Next.js image optimizer does
 * not exist without a server.
 *
 * @type {import('next').NextConfig}
 */
const config = {
  turbopack: { root: process.cwd() },
  trailingSlash: true,
  output: 'export',
  reactStrictMode: true,
  images: { unoptimized: true },
  // Next.js writes an AGENTS.md into the project on every dev run; the site
  // has its own guidance in the repository's AGENTS.md, and a generated file
  // would only show up as an uncommitted change.
  agentRules: false,
  // `next dev` is reached through 127.0.0.1 as well as localhost. Without this
  // the dev server answers HMR and dev-font requests with a cross-origin
  // block, so the page loads without hot reload and with fallback fonts.
  allowedDevOrigins: ['127.0.0.1'],
};

export default withMDX(config);
