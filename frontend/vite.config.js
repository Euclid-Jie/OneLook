import { rmSync } from 'node:fs'
import { resolve } from 'node:path'

import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// Wails loads the built assets from frontend/dist through an embedded FS, so the
// base must be relative.
//
// emptyOutDir stays false so dist/.gitkeep survives (//go:embed needs the
// directory to exist), which means stale hashed bundles would otherwise pile up
// and get embedded into the exe. Drop the previous bundle before each build.
function cleanStaleBundle() {
  return {
    name: 'onelook-clean-stale-bundle',
    apply: 'build',
    buildStart() {
      rmSync(resolve(process.cwd(), 'dist/assets'), { recursive: true, force: true })
      rmSync(resolve(process.cwd(), 'dist/index.html'), { force: true })
    },
  }
}

export default defineConfig({
  base: './',
  plugins: [vue(), cleanStaleBundle()],
  build: {
    outDir: 'dist',
    // Keep the directory contents (including .gitkeep, which main.go's
    // //go:embed relies on) instead of wiping them on every build.
    emptyOutDir: false,
    target: 'es2020',
  },
  server: {
    port: 34115,
    strictPort: true,
  },
})
