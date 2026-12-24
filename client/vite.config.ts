import { defineConfig } from "vite";

// `npm run dev` serves the client on :5173 and proxies the game socket to a
// locally running riftd on :8080, plus the replay API.
export default defineConfig({
  server: {
    proxy: {
      "/ws": { target: "ws://localhost:8080", ws: true },
      "/api": { target: "http://localhost:8080" },
    },
  },
  test: {
    environment: "node",
  },
});
