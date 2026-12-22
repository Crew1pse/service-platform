import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
import tailwindcss from "@tailwindcss/vite";

const apiTarget = process.env.VITE_API_PROXY || "http://127.0.0.1:8080";
const proxy = { "/api": { target: apiTarget, changeOrigin: true } };

export default defineConfig({
  server: { proxy },
  preview: { proxy },
  plugins: [vue(), tailwindcss()],
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes("/node_modules/echarts/") || id.includes("/node_modules/zrender/")) {
            return "charts";
          }
        },
      },
    },
  },
});
