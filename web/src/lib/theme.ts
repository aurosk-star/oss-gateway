export type Theme = "system" | "light" | "dark"

const key = "oss-gateway-theme"
const media = "(prefers-color-scheme: dark)"
const changeEvent = "oss-gateway-theme-change"
let currentTheme: Theme | undefined

export function getTheme(): Theme {
  if (currentTheme !== undefined) return currentTheme
  try {
    const stored = window.localStorage.getItem(key)
    if (stored === "light" || stored === "dark") return stored
  } catch {
    // The browser may block storage while still allowing theme changes in this tab.
  }
  return "system"
}

export function setTheme(theme: Theme) {
  currentTheme = theme
  try {
    window.localStorage.setItem(key, theme)
  } catch {
    // The preference remains available in memory.
  }
  window.dispatchEvent(new Event(changeEvent))
}

export function subscribeTheme(onChange: () => void) {
  function onStorage(event: StorageEvent) {
    if (event.key !== key && event.key !== null) return
    currentTheme = undefined
    onChange()
  }
  window.addEventListener(changeEvent, onChange)
  window.addEventListener("storage", onStorage)
  return () => {
    window.removeEventListener(changeEvent, onChange)
    window.removeEventListener("storage", onStorage)
  }
}

export function observeDocumentTheme() {
  const scheme = window.matchMedia(media)
  function apply() {
    const theme = getTheme()
    document.documentElement.classList.toggle("dark", theme === "dark" || (theme === "system" && scheme.matches))
  }
  apply()
  const unsubscribe = subscribeTheme(apply)
  scheme.addEventListener("change", apply)
  return () => {
    unsubscribe()
    scheme.removeEventListener("change", apply)
  }
}

// Resolve the theme before the browser paints the server-rendered page.
export const themeScript = `(() => {
  let theme;
  try { theme = localStorage.getItem(${JSON.stringify(key)}); } catch {}
  document.documentElement.classList.toggle("dark",
    theme === "dark" || (theme !== "light" && matchMedia(${JSON.stringify(media)}).matches));
})()`
