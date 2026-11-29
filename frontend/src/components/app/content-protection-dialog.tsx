import { useEffect, useState } from "react"

import { showError, showSuccess } from "@/components/app/admin-notifications"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { getSiteSettings, saveSiteSettings } from "@/lib/api"

export const contentCopyProtectionSetting = "content_copy_protection"
export const devToolsDetectionSetting = "devtools_detection"
const devToolsGoogleSearchSetting = "devtools_google_search"
const devToolsDebugShortcutSetting = "devtools_debug_shortcut"

const options = [
  { key: contentCopyProtectionSetting, label: "限制正文复制", description: "限制详情页正文复制。链接、表单和代码块仍可复制。" },
  { key: devToolsDetectionSetting, label: "检测开发者工具", description: "在本站所有公开页面检测开发者工具，默认显示可关闭的提示。" },
  { key: devToolsGoogleSearchSetting, label: "检测后跳转到 Google", description: "检测到开发者工具后，跳转到本站主域名的 Google 搜索结果。" },
] as const

type ProtectionSettings = Record<(typeof options)[number]["key"], boolean> & {
  [devToolsDebugShortcutSetting]: string
}

export function ContentProtectionDialog({ siteId, siteName, onClose }: {
  siteId: number
  siteName: string
  onClose: () => void
}) {
  const [settings, setSettings] = useState<ProtectionSettings | null>(null)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let active = true
    getSiteSettings(siteId).then(saved => {
      if (active) setSettings({
        [contentCopyProtectionSetting]: saved[contentCopyProtectionSetting] === "true",
        [devToolsDetectionSetting]: saved[devToolsDetectionSetting] === "true",
        [devToolsGoogleSearchSetting]: saved[devToolsGoogleSearchSetting] === "true",
        [devToolsDebugShortcutSetting]: saved[devToolsDebugShortcutSetting] ?? "",
      })
    }).catch(error => {
      if (active) {
        showError(error, "加载内容保护设置失败")
        onClose()
      }
    })
    return () => { active = false }
  }, [siteId, onClose])

  async function save(event: React.FormEvent) {
    event.preventDefault()
    if (!settings || saving) return
    setSaving(true)
    try {
      const saved = Object.fromEntries(options.map(({ key }) => [key, String(settings[key])]))
      saved[devToolsDebugShortcutSetting] = settings[devToolsDebugShortcutSetting].trim()
      await saveSiteSettings(saved, siteId)
      showSuccess("内容保护设置已保存，请执行全站发布")
      onClose()
    } catch (error) {
      showError(error, "保存内容保护设置失败")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open onOpenChange={open => { if (!open && !saving) onClose() }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>内容保护 · {siteName}</DialogTitle>
          <DialogDescription>保存并全站发布后生效。</DialogDescription>
        </DialogHeader>
        <form onSubmit={save} className="space-y-4">
          {options.filter(({ key }) => key !== devToolsGoogleSearchSetting || settings?.[devToolsDetectionSetting]).map(({ key, label, description }) => (
            <div key={key} className="flex items-center justify-between gap-4 rounded-lg border p-4">
              <div className="space-y-1">
                <Label id={`${key}-label`} htmlFor={key}>{label}</Label>
                <p id={`${key}-description`} className="text-sm text-muted-foreground">{description}</p>
              </div>
              <Switch
                id={key}
                aria-labelledby={`${key}-label`}
                aria-describedby={`${key}-description`}
                disabled={!settings || saving}
                checked={settings?.[key] === true}
                onCheckedChange={checked => setSettings(current => current && { ...current, [key]: checked })}
              />
            </div>
          ))}
          {settings?.[devToolsDetectionSetting] && settings[devToolsGoogleSearchSetting] && (
            <div className="space-y-2 rounded-lg border p-4">
              <Label htmlFor={devToolsDebugShortcutSetting}>调试快捷键</Label>
              <Input
                id={devToolsDebugShortcutSetting}
                aria-describedby="devtools-debug-shortcut-description"
                autoCapitalize="off"
                autoComplete="off"
                spellCheck={false}
                pattern="[A-Za-z0-9]*"
                disabled={saving}
                value={settings[devToolsDebugShortcutSetting]}
                onChange={event => {
                  const value = event.target.value
                  setSettings(current => current && { ...current, [devToolsDebugShortcutSetting]: value })
                }}
              />
              <p id="devtools-debug-shortcut-description" className="text-sm text-muted-foreground">
                使用英文字母或数字。在前台页面空白处输入后可暂停当前标签页的跳转。留空则关闭。
              </p>
            </div>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>取消</Button>
            <Button type="submit" disabled={!settings || saving}>{saving ? "保存中…" : "保存"}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
