import { defineConfig } from "vite"
import { fileURLToPath, URL } from "node:url"
import { tanstackStart } from "@tanstack/react-start/plugin/vite"
import react from "@vitejs/plugin-react"
import tailwind from "@tailwindcss/vite"

const apiOrigin = process.env.API_ORIGIN ?? "http://127.0.0.1:18473"

export default defineConfig({
  plugins: [tailwind(), tanstackStart(), react()],
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  server: {
    host: "127.0.0.1",
    port: 14327,
    proxy: {
      "^/api(?:/|$)": apiOrigin,
      "^/uploads(?:/|$)": apiOrigin,
    },
  },
})
