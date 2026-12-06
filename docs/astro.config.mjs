import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import mermaid from 'astro-mermaid';
import { satteri } from '@astrojs/markdown-satteri';
import sincePlugin from './src/plugins/since.mjs';

const site = process.env.SITE_URL || 'http://localhost:4321';
const base = process.env.BASE_PATH || '/';
// The share image, drawn by `mise run docs:ogimage` (scripts/ogimage.sh).
const ogImage = new URL(`${base.replace(/\/$/, '')}/ogimage/plan.png`, site).href;

export default defineConfig({
  site,
  base,
  markdown: {
    // Marks the rows of field and flag tables with the release they arrived in.
    processor: satteri({ mdastPlugins: [sincePlugin()] }),
  },
  integrations: [
    // Node and edge colors are overridden in custom.css to match the site.
    mermaid({ mermaidConfig: { fontFamily: "'Geist Sans', sans-serif" } }),
    starlight({
      title: 'gh-infra',
      description: 'Declarative GitHub infrastructure management via YAML',
      head: [
        { tag: 'meta', attrs: { property: 'og:image', content: ogImage } },
        { tag: 'meta', attrs: { property: 'og:image:width', content: '1200' } },
        { tag: 'meta', attrs: { property: 'og:image:height', content: '630' } },
        { tag: 'meta', attrs: { property: 'og:image:alt', content: 'gh-infra: a repository manifest in YAML and the plan it produces' } },
        { tag: 'meta', attrs: { name: 'twitter:image', content: ogImage } },
      ],
      social: [
        { icon: 'github', label: 'GitHub', href: 'https://github.com/babarot/gh-infra' },
      ],
      editLink: {
        baseUrl: 'https://github.com/babarot/gh-infra/edit/main/docs/',
      },
      logo: {
        dark: './src/assets/logo-dark.svg',
        light: './src/assets/logo-light.svg',
      },
      pagination: false,
      components: {
        Hero: './src/components/Hero.astro',
        PageTitle: './src/components/PageTitle.astro',
        Search: './src/components/Search.astro',
        ThemeSelect: './src/components/ThemeSelect.astro',
      },
      customCss: [
        '@fontsource/geist-sans/400.css',
        '@fontsource/geist-sans/500.css',
        '@fontsource/geist-sans/600.css',
        '@fontsource/geist-mono/400.css',
        '@fontsource/geist-mono/500.css',
        './src/styles/custom.css',
      ],
      sidebar: [
        { label: 'Introduction', items: [{ autogenerate: { directory: 'introduction' } }] },
        {
          label: 'Resources',
          items: [
            'resources/overview',
            { label: 'Repository', items: [{ autogenerate: { directory: 'resources/repository' } }] },
            { label: 'RepositorySet', items: [{ autogenerate: { directory: 'resources/repository-set' } }] },
            { label: 'File', items: [{ autogenerate: { directory: 'resources/file' } }] },
            { label: 'FileSet', items: [{ autogenerate: { directory: 'resources/fileset' } }] },
          ],
        },
        { label: 'Commands', items: [{ autogenerate: { directory: 'commands' } }] },
        { label: 'Guides', items: [{ autogenerate: { directory: 'patterns' } }] },
        { label: 'Internals', items: [{ autogenerate: { directory: 'internals' } }] },
      ],
    }),
  ],
});
