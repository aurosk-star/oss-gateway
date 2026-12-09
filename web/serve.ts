import { file } from "bun"
import { isIP } from "node:net"

const apiOrigin = new URL(process.env.API_ORIGIN ?? "http://127.0.0.1:18473")
if (
  !["http:", "https:"].includes(apiOrigin.protocol) ||
  apiOrigin.pathname !== "/" || apiOrigin.search || apiOrigin.hash || apiOrigin.username || apiOrigin.password
) {
  throw new Error("API_ORIGIN must be an HTTP(S) origin with no path or credentials")
}

const port = Number(process.env.PORT ?? 14327)
const hostname = process.env.HOST ?? "127.0.0.1"
const trustedEdge = process.env.WEB_TRUSTED_PROXY?.trim()
if (trustedEdge && !isIP(trustedEdge)) throw new Error("WEB_TRUSTED_PROXY must be an IP address")
const clientRoot = new URL("./dist/client/", import.meta.url)
const entry = new URL("./dist/server/server.js", import.meta.url)
if (!await file(entry).exists()) throw new Error("Run bun run build before starting the Web server")
const { default: start } = await import(entry.href) as { default: { fetch: (request: Request) => Promise<Response> } }

function withoutHopByHopHeaders(source: Headers) {
  const headers = new Headers(source)
  const connectionHeaders = headers.get("connection")?.split(",").map((header) => header.trim()) ?? []
  for (const name of [
    ...connectionHeaders.filter((header) => /^[a-z0-9!#$%&'*+.^_`|~-]+$/i.test(header)),
    "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
    "te", "trailer", "transfer-encoding", "upgrade",
  ]) headers.delete(name)
  return headers
}

async function proxyAPI(request: Request, url: URL, peerAddress?: string) {
  const upstream = new URL(apiOrigin)
  upstream.pathname = url.pathname
  upstream.search = url.search

  const headers = withoutHopByHopHeaders(request.headers)
  for (const name of ["forwarded", "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto", "x-real-ip"]) {
    headers.delete(name)
  }
  if (peerAddress) headers.set("x-forwarded-for", peerAddress)
  let publicURL = url
  if (trustedEdge && peerAddress?.replace(/^::ffff:/, "") === trustedEdge) {
    const host = request.headers.get("x-forwarded-host")
    const scheme = request.headers.get("x-forwarded-proto")
    if (host && (scheme === "https" || scheme === "http") && !/[\s,/?#@\\]/.test(host)) {
      try {
        publicURL = new URL(scheme + "://" + host)
      } catch {
        return new Response(null, { status: 400 })
      }
    }
    const client = request.headers.get("x-forwarded-for")?.trim()
    if (client && isIP(client)) headers.set("x-forwarded-for", client)
  }
  headers.set("x-forwarded-host", publicURL.host)
  headers.set("x-forwarded-proto", publicURL.protocol.slice(0, -1))
  headers.set("accept-encoding", "identity")
  try {
    const response = await fetch(upstream, {
      method: request.method,
      headers,
      body: request.body,
      redirect: "manual",
      signal: request.signal,
    })

    return new Response(response.body, {
      status: response.status,
      headers: withoutHopByHopHeaders(response.headers),
    })
  } catch {
    return Response.json({ code: 502, message: "API 暂时不可用", data: null }, { status: 502 })
  }
}

const server = Bun.serve({
  hostname,
  port,
  idleTimeout: 120,
  // Match the API limit of 50 files of up to 32 MiB plus multipart overhead.
  maxRequestBodySize: (50 * 32 + 1) * 1024 ** 2,
  development: false,
  async fetch(request, server) {
    const url = new URL(request.url)
    const { pathname } = url
    if (/^\/(?:api|uploads)(?:\/|$)/.test(pathname)) {
      return proxyAPI(request, url, server.requestIP(request)?.address)
    }

    if (pathname.startsWith("/assets/")) {
      if (request.method !== "GET" && request.method !== "HEAD") {
        return new Response(null, { status: 405, headers: { Allow: "GET, HEAD" } })
      }
      if (!/^\/assets\/[\w.-]+$/.test(pathname)) return new Response(null, { status: 404 })
      const asset = file(new URL("." + pathname, clientRoot))
      if (!await asset.exists()) return new Response(null, { status: 404 })
      return new Response(request.method === "HEAD" ? null : asset, {
        headers: {
          "Cache-Control": "public, max-age=31536000, immutable",
          "Content-Type": asset.type,
          "Content-Length": String(asset.size),
        },
      })
    }

    return start.fetch(request)
  },
})

console.log(`OSS Gateway Web · ${server.url}`)
