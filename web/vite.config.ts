import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

const apiProxy = process.env.VIRTOKA_API_PROXY ?? "http://127.0.0.1:18006";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: "react", test: /\/node_modules\/(react|react-dom|scheduler)\// },
            { name: "i18n", test: /\/src\/i18n\.tsx$/, includeDependenciesRecursively: false },
            // Keep shared UI together without pulling in dependencies of lazy routes.
            { name: "ui", test: /\/src\/components\/ui\.tsx$/, includeDependenciesRecursively: true },
            { name: "shell", test: /\/src\/main\.tsx$/, includeDependenciesRecursively: true },
          ],
        },
      },
    },
  },
  server: {
    host: "127.0.0.1",
    port: 5173,
    proxy: {
      "/api": {
        target: apiProxy,
        changeOrigin: true,
        ws: true,
      },
    },
  },
});
