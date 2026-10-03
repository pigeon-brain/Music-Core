import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import desktopPackage from '../platforms/desktop/package.json';
const version = desktopPackage.version;
export default defineConfig({
  plugins: [react()],
  define: {__MUSIC_CORE_VERSION__: JSON.stringify(version)},
  base: "./",
  build: {rollupOptions: {input: {main: "index.html", connect: "connect.html"}}},
  server: {
    proxy: {
      "/api": "http://127.0.0.1:8780",
      "/health": "http://127.0.0.1:8780",
    },
  },
});
