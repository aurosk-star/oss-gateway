import { ApiError } from "@/lib/api"

export type FileTransfer = { phase: "sending"; percent: number | null } | { phase: "processing" }

export function uploadMultipart<T>(path: string, data: FormData, onTransfer: (transfer: FileTransfer) => void) {
  return new Promise<T>((resolve, reject) => {
    const request = new XMLHttpRequest()
    request.upload.onprogress = (event) => {
      if (event.lengthComputable && event.total > 0) {
        onTransfer({ phase: "sending", percent: Math.floor(event.loaded / event.total * 100) })
      }
    }
    request.upload.onload = () => onTransfer({ phase: "processing" })
    request.open("POST", "/api" + path)
    request.responseType = "json"
    request.onloadend = () => {
      const ok = request.status >= 200 && request.status < 300
      const body = request.response as { code?: number; message?: string; msg?: string; data: T } | null
      if (!ok || typeof body?.code !== "number" || body.code >= 400) {
        const status = ok ? (body?.code ?? 502) : request.status
        reject(new ApiError(status, body?.message || body?.msg || "服务暂时不可用，请重试。", body?.data))
        return
      }
      resolve(body.data)
    }
    request.send(data)
  })
}
