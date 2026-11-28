import react from '@vitejs/plugin-react';
import { defineConfig, transformWithEsbuild } from 'vite';
import { readFileSync } from 'node:fs';

export default defineConfig({
  base: '/account-ui/',
  plugins: [
    {
      name: 'jsx-in-js',
      transform(code, id) {
        if (/src\/.*\.js$/.test(id)) return transformWithEsbuild(code, id, { loader: 'jsx', jsx: 'automatic' });
      },
    },
    react(),
    {
      // The upstream SCSS importer uses \S for node_modules paths, which breaks
      // workspaces containing spaces. We use the shipped default-theme CSS and
      // retain the same cascade layer without recompiling the theme at runtime.
      name: 'semi-default-css-layer',
      load(id) {
        if (/@douyinfe\/semi-(ui|icons|foundation)\/lib\/.+\.css$/.test(id)) {
          return `@layer semi {\n${readFileSync(id, 'utf8')}\n}`;
        }
      },
    },
  ],
  optimizeDeps: { esbuildOptions: { loader: { '.js': 'jsx' } } },
  build: { outDir: '../dist/account-ui', emptyOutDir: true },
});
