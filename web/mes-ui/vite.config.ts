import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Проксирование API на MES Core в среде DEV без искажения маршрутов /api/v1/*.
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: "http://127.0.0.1:8080",
        changeOrigin: true,
      },
    },
  },
});
