import { lazy, Suspense, useEffect, useRef, useState } from "react"
import { Button } from "@/components/ui/button"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import type { VerifyMethod } from "@/lib/api"
import capWasmURL from "@cap.js/wasm/browser/cap_wasm_bg.wasm?url"

const Turnstile = lazy(() => import("@marsidev/react-turnstile").then(({ Turnstile }) => ({ default: Turnstile })))

export function Verification({
  method,
  siteKey,
  onToken,
}: {
  method: VerifyMethod
  siteKey: string
  onToken: (token: string) => void
}) {
  const [error, setError] = useState<Error | null>(null)
  const [attempt, setAttempt] = useState(0)
  function verify(token: string) {
    setError(null)
    onToken(token)
  }
  function fail(message: string) {
    setError(new Error(message))
    onToken("")
  }
  function reset() {
    verify("")
    setAttempt((value) => value + 1)
  }

  if (method === "none") return null

  return (
    <div className="flex flex-col gap-2">
      {error ? (
        <ErrorNotice error={error} retry={reset} />
      ) : method === "turnstile" ? (
        <Suspense fallback={<Loading>正在加载验证</Loading>}>
          <Turnstile
            key={attempt}
            siteKey={siteKey}
            options={{ size: "flexible", language: "zh-cn" }}
            onSuccess={verify}
            onExpire={() => fail("验证已过期，请重试。")}
            onError={() => fail("验证服务暂时不可用，请重试。")}
          />
        </Suspense>
      ) : <CapWidget key={attempt} onToken={onToken} />}
    </div>
  )
}

function CapWidget({ onToken }: { onToken: (token: string) => void }) {
  const host = useRef<HTMLDivElement>(null)
  const [failed, setFailed] = useState(false)
  const [loading, setLoading] = useState(true)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const container = host.current
    if (!container) return
    let active = true
    let widget: HTMLElement | undefined
    const solve = (event: Event) => {
      const { token } = (event as CustomEvent<{ token: string }>).detail
      if (token) onToken(token)
    }
    const error = () => {
      onToken("")
      setFailed(true)
    }

    Object.assign(window, { CAP_CUSTOM_WASM_URL: capWasmURL })
    void import("@cap.js/widget").then(() => {
      if (!active) return
      widget = document.createElement("cap-widget")
      widget.setAttribute("data-cap-api-endpoint", "/api/verify/cappow/")
      widget.setAttribute("data-cap-i18n-initial-state", "点击进行人机验证")
      widget.addEventListener("solve", solve)
      widget.addEventListener("error", error)
      widget.addEventListener("reset", () => onToken(""))
      container.append(widget)
    }).catch(() => {
      if (active) setFailed(true)
    }).finally(() => {
      if (active) setLoading(false)
    })

    return () => {
      active = false
      widget?.remove()
    }
  }, [attempt, onToken])

  return (
    <div className="flex flex-col items-start gap-2">
      {loading ? <Loading>正在加载验证</Loading> : null}
      <div ref={host} hidden={failed} />
      {failed ? (
        <Button type="button" variant="outline" onClick={() => {
          setFailed(false)
          setLoading(true)
          setAttempt((value) => value + 1)
        }}>
          重新加载人机验证
        </Button>
      ) : null}
    </div>
  )
}
