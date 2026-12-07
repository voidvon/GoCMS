declare global {
  interface Window {
    __GOCMS_ADMIN_BASE__?: string
  }
}

export const defaultAdminBase = "/admin"

export function getAdminBase(): string {
  const configured = typeof window !== "undefined" ? window.__GOCMS_ADMIN_BASE__ : undefined
  if (typeof configured === "string") {
    const trimmed = configured.trim().replace(/\/+$/, "")
    if (trimmed.startsWith("/") && trimmed.length > 1) {
      return trimmed
    }
  }
  return defaultAdminBase
}

export function adminApiPath(path: string): string {
  const base = getAdminBase()
  if (base === defaultAdminBase) {
    return path
  }
  if (path.startsWith("/api/admin/")) {
    return `${base}/api/${path.slice("/api/admin/".length)}`
  }
  if (path === "/api/admin") {
    return `${base}/api`
  }
  return path
}

export function replaceAdminBaseInLocation(nextBase: string): string {
  const currentBase = getAdminBase()
  const targetBase = nextBase.trim().replace(/\/+$/, "") || defaultAdminBase
  const pathname = window.location.pathname
  let rest = "/"
  if (pathname === currentBase) {
    rest = "/"
  } else if (pathname.startsWith(`${currentBase}/`)) {
    rest = pathname.slice(currentBase.length) || "/"
  }
  return `${targetBase}${rest}${window.location.search}${window.location.hash}`
}

export function generateRandomAdminPath(): string {
  const letters = "abcdefghijklmnopqrstuvwxyz"
  const chars = "abcdefghijklmnopqrstuvwxyz0123456789"
  const bytes = new Uint8Array(10)
  if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
    crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i += 1) {
      bytes[i] = Math.floor(Math.random() * 256)
    }
  }
  let slug = letters[bytes[0] % letters.length]
  for (let i = 1; i < bytes.length; i += 1) {
    slug += chars[bytes[i] % chars.length]
  }
  return `/${slug}`
}
