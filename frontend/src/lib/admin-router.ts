import { useCallback, useEffect, useState } from "react"

import { getAdminBase } from "@/lib/admin-base"

export type AdminView = "security" | "redirects" | "commerce-dimensions" | "orders" | "mail" | "member-login" | "geography" | "database-backup" | "sites" | "payments" | "members" | "overview" | "content" | "categories" | "models" | "languages" | "messages" | "publish" | "theme" | "api-keys" | "media" | "users" | "logs" | "traffic"

const adminViewSlugs: Record<AdminView, string> = {
  security: "security",
  redirects: "redirects",
  "commerce-dimensions": "commerce-dimensions",
  orders: "orders",
  mail: "mail",
  "member-login": "member-login",
  geography: "geography",
  "database-backup": "database-backup",
  payments: "payments",
  sites: "sites",
  members: "members",
  logs: "logs",
  traffic: "traffic",
  users: "users",
  media: "media",
  overview: "",
  publish: "publish",
  theme: "theme",
  content: "content",
  categories: "categories",
  models: "models",
  languages: "languages",
  messages: "messages",
  "api-keys": "api-keys",
}

function normalizedPath(pathname: string) {
  const base = getAdminBase()
  if (pathname === base) {
    return `${base}/`
  }
  return pathname.replace(/\/+$/, "") || "/"
}

export function pathForView(view: AdminView) {
  const base = getAdminBase()
  const slug = adminViewSlugs[view]
  return slug ? `${base}/${slug}` : `${base}/`
}

export function viewForPath(pathname: string): AdminView {
  const path = normalizedPath(pathname)
  for (const view of Object.keys(adminViewSlugs) as AdminView[]) {
    if (normalizedPath(pathForView(view)) === path) {
      return view
    }
  }
  return "overview"
}

export function useAdminRoute() {
  const [view, setView] = useState<AdminView>(() => viewForPath(window.location.pathname))

  useEffect(() => {
    const handlePopState = () => setView(viewForPath(window.location.pathname))
    window.addEventListener("popstate", handlePopState)
    return () => window.removeEventListener("popstate", handlePopState)
  }, [])

  useEffect(() => {
    const base = getAdminBase()
    const canonicalPath = pathForView(view)
    if ((window.location.pathname === base || window.location.pathname.startsWith(`${base}/`)) && window.location.pathname !== canonicalPath) {
      window.history.replaceState(null, "", canonicalPath)
    }
  }, [view])

  const navigate = useCallback((nextView: AdminView) => {
    const nextPath = pathForView(nextView)
    if (window.location.pathname !== nextPath) {
      window.history.pushState(null, "", nextPath)
    }
    setView(nextView)
  }, [])

  return { view, navigate }
}
