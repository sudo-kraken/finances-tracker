import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// Assets are bundled at absolute root paths so the SPA works when served from
// the Go server at the same URLs (base "/" is also what the built index.html
// references).
export default defineConfig({
  base: "/",
  plugins: [react()],
  server: {
    // Dev-only convenience: proxy API/page requests to the Go server
    // (PORT defaults to 7070). Relative fetches in the app stay untouched.
    proxy: {
      "/api": "http://localhost:7070",
      "/auth": "http://localhost:7070",
      "/logout": "http://localhost:7070",
      "/months": "http://localhost:7070",
      "/account": "http://localhost:7070",
      "/bill": "http://localhost:7070",
      "/income": "http://localhost:7070",
    },
  },
});
