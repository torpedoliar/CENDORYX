import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { viteSingleFile } from 'vite-plugin-singlefile'

// `pnpm build:file` → satu file HTML mandiri (bisa dibuka dengan double-click, tanpa server)
export default defineConfig(({ mode }) => {
  const single = mode === 'singlefile'
  return {
    plugins: [react(), tailwindcss(), ...(single ? [viteSingleFile()] : [])],
    server: { port: 5173 },
    build: single
      ? { outDir: 'dist-file', assetsInlineLimit: 100_000_000, cssCodeSplit: false }
      : undefined,
  }
})
