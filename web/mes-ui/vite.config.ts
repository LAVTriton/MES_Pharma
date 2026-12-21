import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Проксирование API на MES Core в среде DEV.
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": { target: "http://localhost:8080", changeOrigin: true, rewrite: (p) => p.replace(/^\/api/, "") },
    },
  },
});
