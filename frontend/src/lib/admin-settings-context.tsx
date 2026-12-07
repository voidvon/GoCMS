import { createContext, useContext, useEffect, useState, type ReactNode } from "react"

import { defaultAdminBase } from "@/lib/admin-base"
import { getAdminSettings, updateAdminName, updateAdminPath } from "@/lib/api"
import { getErrorMessage } from "@/lib/errors"

export const defaultAdminName = "GoCMS 后台"

type AdminSettings = {
  adminName: string | undefined
  adminPath: string | undefined
  displayName: string
  loadError: string
  retry: () => void
  saveAdminName: (name: string) => Promise<string>
  saveAdminPath: (path: string) => Promise<string>
}

const AdminSettingsContext = createContext<AdminSettings | undefined>(undefined)

export function AdminSettingsProvider({ children }: { children: ReactNode }) {
  const [adminName, setAdminName] = useState<string>()
  const [adminPath, setAdminPath] = useState<string>()
  const [loadError, setLoadError] = useState("")
  const [attempt, setAttempt] = useState(0)
  const displayName = adminName || defaultAdminName

  useEffect(() => {
    let active = true
    getAdminSettings().then(({ admin_name, admin_path }) => {
      if (!active) return
      setAdminName(admin_name)
      setAdminPath(admin_path || defaultAdminBase)
    }).catch((error: unknown) => {
      if (active) setLoadError(getErrorMessage(error, "读取后台设置失败"))
    })
    return () => { active = false }
  }, [attempt])

  useEffect(() => {
    const initialTitle = document.title
    document.title = `${displayName} · 内容管理`
    return () => { document.title = initialTitle }
  }, [displayName])

  function retry() {
    setLoadError("")
    setAttempt((current) => current + 1)
  }

  async function saveAdminName(name: string) {
    const { admin_name, admin_path } = await updateAdminName(name)
    setAdminName(admin_name)
    if (admin_path) setAdminPath(admin_path)
    return admin_name
  }

  async function saveAdminPath(path: string) {
    const { admin_name, admin_path } = await updateAdminPath(path)
    setAdminName(admin_name)
    const normalized = admin_path || defaultAdminBase
    setAdminPath(normalized)
    return normalized
  }

  return (
    <AdminSettingsContext.Provider value={{ adminName, adminPath, displayName, loadError, retry, saveAdminName, saveAdminPath }}>
      {children}
    </AdminSettingsContext.Provider>
  )
}

export function useAdminSettings() {
  const settings = useContext(AdminSettingsContext)
  if (!settings) throw new Error("Admin settings must be used within AdminSettingsProvider")
  return settings
}
