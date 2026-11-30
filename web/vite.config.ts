import { fileURLToPath } from "node:url";
import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, fileURLToPath(new URL("..", import.meta.url)), "S2AM_LISTEN_ADDR");
  const listenAddr = env.S2AM_LISTEN_ADDR || "127.0.0.1:33777";
  // Wildcard bind addresses must be reached through loopback by the proxy.
  const proxyAddr = listenAddr.replace(/^(?=:)|^0\.0\.0\.0(?=:)|^\[::\](?=:)/, "127.0.0.1");
  const target = new URL(`http://${proxyAddr}`).origin;

  return {
    plugins: [react()],
    build: {
      outDir: "../internal/web/dist",
      emptyOutDir: true,
      sourcemap: false,
    },
    server: {
      port: 5173,
      proxy: {
        "/api": target,
        "/healthz": target,
        "/readyz": target,
      },
    },
  };
});
