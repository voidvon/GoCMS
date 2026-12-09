import { mediaImageAccept } from "@/lib/media"
import { useDialogState } from "@/lib/use-dialog-state"
import { useEffect, useMemo, useRef, useState, type ChangeEvent, type FormEvent } from "react"
import { ArrowDown, ArrowUp, ExternalLink, FileText, ImagePlus, Library, LoaderCircle, Plus, RefreshCw, Search, Trash2, Upload, X } from "lucide-react"

import {
  createContent,
  deleteContent,
  getCategoryOptions,
  getContent,
  getContentItem,
  getContentEditorSchema,
  publishContent,
  uploadMedia,
  type CategoryOption,
  type AdminUser,
  type Content,
  type ContentListItem,
  type ContentInput,
  type ContentTranslationItem,
  type Language,
  type MediaAsset,
  type ModelField,
  type SaveResponse,
  type ContentEditorModel,
  updateContent,
} from "@/lib/api"
import { usePublication } from "@/lib/publication-context"
import { useLanguage } from "@/lib/language-context"
import { useSite } from "@/lib/site-context"
import { showError, showSuccess } from "@/components/app/admin-notifications"
import { ContentCommerceEditor, commerceDraft, commercePayload } from "@/components/app/content-commerce-editor"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Textarea } from "@/components/ui/textarea"
import { ScrollArea } from "@/components/ui/scroll-area"
import { ConfirmDialog, IconButton, InlineAlert, SearchField } from "@/components/app/app-ui"
import { PaginatedTable } from "@/components/app/paginated-table"
import { MediaPickerDialog } from "@/components/app/media-picker-dialog"
import { MediaPreviewImage } from "@/components/app/media-preview-image"
import { RichTextEditor } from "@/components/app/rich-text-editor"
import { flattenCategoryTree, formatCategoryName } from "@/lib/category-tree"
import { TimeText } from "@/components/app/time-text"

function buildInitialContentTranslations(
  content: ContentInput,
  defaultLang: string,
  availableLanguages: Array<{ code: string }>,
): Record<string, ContentTranslationItem> {
  const source = content.translations || {}
  const output: Record<string, ContentTranslationItem> = {}

  for (const lang of availableLanguages) {
    if (source[lang.code]) {
      output[lang.code] = {
        title: source[lang.code].title || "",
        summary: source[lang.code].summary || "",
        content: source[lang.code].content || "",
        seo_title: source[lang.code].seo_title || "",
        description: source[lang.code].description || "",
        extra_data: source[lang.code].extra_data || {},
        publish_status: source[lang.code].publish_status || "published",
      }
    } else {
      output[lang.code] = {
        title: "",
        summary: "",
        content: "",
        seo_title: "",
        description: "",
        extra_data: {},
        publish_status: "published",
      }
    }
  }

  // Rendered fields may contain fallback values. Existing translations retain
  // their stored empty fields when the editor opens and saves them.
  if (Object.keys(source).length > 0 || (content.lang && content.lang !== defaultLang)) return output

  output[defaultLang] = {
    title: content.title || "",
    summary: content.summary || "",
    content: content.content || "",
    seo_title: content.seo_title || "",
    description: content.description || "",
    extra_data: content.extra_data || {},
    publish_status: "published",
  }

  return output
}

function FieldLabel({
  label,
  isRequired,
  isTranslatable,
  isMultiLangActive,
  htmlFor,
}: {
  label: string
  isRequired?: boolean
  isTranslatable?: boolean
  isMultiLangActive?: boolean
  htmlFor?: string
}) {
  return (
    <div className="flex items-center gap-1.5">
      <Label htmlFor={htmlFor} className="cursor-pointer">
        {label}
        {isRequired ? <span className="text-destructive"> *</span> : null}
      </Label>
      {isMultiLangActive && (
        isTranslatable ? (
          <span className="text-[10px] leading-tight text-blue-600 dark:text-blue-400 bg-blue-50 dark:bg-blue-950/60 px-1 py-0.5 rounded border border-blue-200/60 dark:border-blue-800/60 font-normal">
            多语言
          </span>
        ) : (
          <span className="text-[10px] leading-tight text-muted-foreground bg-muted px-1 py-0.5 rounded font-normal">
            通用
          </span>
        )
      )}
    </div>
  )
}

const pageSize = 20
const visibilityOptions = [
  { value: "all", label: "全部状态" },
  { value: "1", label: "公开" },
  { value: "0", label: "隐藏" },
] as const

const emptyContent: ContentInput = {
  title: "",
  code: "",
  category_id: 0,
  summary: "",
  content: "",
  cover_image: "",
  published_at: "",
  source: "",
  seo_title: "",
  description: "",
  order_id: 0,
  featured: 0,
  visible: 0,
  model_id: 1,
  extra_data: {},
}

function categoryName(categories: CategoryOption[], categoryID: number) {
  const found = categories.find((category) => category.id === categoryID)
  return found ? formatCategoryName(found) : "未分类"
}

function dateTimeInput(value: string) {
  const normalized = value.trim().replace(" ", "T")
  return normalized.length >= 16 ? normalized.slice(0, 16) : ""
}

function dateTimeValue(value: string) {
  return value ? `${value.replace("T", " ")}:00` : ""
}

type ContentSaveAction = "save" | "publish"

function publicationMessage(result: SaveResponse, action: ContentSaveAction, visible: number) {
  if (action === "save") {
    return visible === 1 ? "内容已保存，公开网站将在下次生成时更新。" : "内容已保存为隐藏。"
  }
  if (!result.publication) return "内容已保存，网站尚未更新。"
  return result.publish_started
    ? "内容已保存，正在更新详情、栏目和首页。可在右上角查看进度。"
    : "内容已保存，已加入发布队列。可在右上角查看进度。"
}

function parseFieldOptions(text: string) {
  if (!text) return []
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean)
    .map((line) => {
      const parts = line.split("==")
      return {
        value: parts[0].trim(),
        label: (parts[1] || parts[0]).trim(),
      }
    })
}

type PhotoItem = {
  url: string
  title: string
}

function parsePhotos(raw: any): PhotoItem[] {
  if (Array.isArray(raw)) {
    return raw.map((item) => {
      if (typeof item === "string") return { url: item, title: "" }
      return { url: item?.url || "", title: item?.title || "" }
    })
  }
  if (typeof raw === "string") {
    const trimmed = raw.trim()
    if (!trimmed) return []
    if (trimmed.startsWith("[") && trimmed.endsWith("]")) {
      try {
        const parsed = JSON.parse(trimmed)
        if (Array.isArray(parsed)) {
          return parsed.map((item) => {
            if (typeof item === "string") return { url: item, title: "" }
            return { url: item?.url || "", title: item?.title || "" }
          })
        }
      } catch {
        // fallback to delimited format
      }
    }
    return trimmed
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean)
      .map((line) => {
        const parts = line.split("::::::")
        if (parts.length >= 3) {
          return { url: parts[0].trim(), title: parts[2].trim() }
        } else if (parts.length === 2) {
          return { url: parts[0].trim(), title: parts[1].trim() }
        }
        return { url: parts[0].trim(), title: "" }
      })
  }
  return []
}

function MultiImageField({
  field,
  value,
  isRequired,
  isMultiLangActive,
  useAsCover,
  languageCode,
  onChange,
  onUploadingChange,
}: {
  field: { field_name: string; field_label: string; description?: string; is_translatable?: boolean }
  value: any
  isRequired: boolean
  isMultiLangActive?: boolean
  useAsCover: boolean
  languageCode?: string
  onChange: (value: PhotoItem[] | ((current: unknown) => PhotoItem[])) => void
  onUploadingChange: (uploading: boolean) => void
}) {
  const photos = useMemo(() => parsePhotos(value), [value])
  const [mediaPickerOpen, setMediaPickerOpen] = useState(false)
  const [uploading, setUploading] = useState(false)
  const fileInputRef = useRef<HTMLInputElement>(null)

  function updateItem(index: number, key: keyof PhotoItem, val: string) {
    const next = photos.map((item, i) => (i === index ? { ...item, [key]: val } : item))
    onChange(next)
  }

  function removeItem(index: number) {
    onChange(photos.filter((_, i) => i !== index))
  }

  function moveItem(index: number, direction: -1 | 1) {
    const target = index + direction
    if (target < 0 || target >= photos.length) return
    const next = [...photos]
    const [moved] = next.splice(index, 1)
    next.splice(target, 0, moved)
    onChange(next)
  }

  function addItem(url = "", title = "") {
    onChange((current) => [...parsePhotos(current), { url, title }])
  }

  async function handleFileUpload(e: ChangeEvent<HTMLInputElement>) {
    const files = Array.from(e.target.files ?? [])
    e.target.value = ""
    if (files.length === 0) return
    setUploading(true)
    onUploadingChange(true)
    const added: PhotoItem[] = []
    try {
      for (const file of files) {
        const res = await uploadMedia(file)
        if (res.asset) {
          added.push({ url: res.asset.url, title: res.asset.original_name || "" })
        }
      }
    } catch (err) {
      showError(err, "图片上传失败")
    } finally {
      if (added.length > 0) onChange((current) => [...parsePhotos(current), ...added])
      setUploading(false)
      onUploadingChange(false)
    }
  }

  return (
    <div className="space-y-3 rounded-md border bg-background/50 p-3 sm:col-span-2">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-2">
        <div>
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
            isTranslatable={field.is_translatable}
            isMultiLangActive={isMultiLangActive}
          />
          {useAsCover || field.description ? (
            <p className="text-xs text-muted-foreground mt-0.5">
              {useAsCover ? "可连续添加多张图片，第一张会作为主图。" : field.description}
            </p>
          ) : null}
        </div>
        <div className="flex items-center gap-2">
          <input
            ref={fileInputRef}
            type="file"
            multiple
            accept={mediaImageAccept}
            className="hidden"
            onChange={handleFileUpload}
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={uploading}
            onClick={() => fileInputRef.current?.click()}
          >
            {uploading ? <LoaderCircle className="size-3.5 animate-spin" /> : <Upload className="size-3.5" />}
            本地上传
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setMediaPickerOpen(true)}
          >
            <Library className="size-3.5" />
            媒体库选取
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => addItem()}
          >
            <Plus className="size-3.5" />
            添加图片项
          </Button>
        </div>
      </div>

      {photos.length === 0 ? (
        <div className="flex flex-col items-center justify-center py-6 text-center text-xs text-muted-foreground">
          <ImagePlus className="size-8 mb-1 opacity-50" />
          <span>暂无图片，点击上方按钮上传或选取</span>
        </div>
      ) : (
        <div className="space-y-2">
          {photos.map((item, index) => (
            <div
              key={index}
              className="flex items-center gap-3 rounded-lg border bg-muted/30 p-2.5 transition-colors hover:bg-muted/50"
            >
              <div className="flex size-14 shrink-0 items-center justify-center overflow-hidden rounded border bg-background">
                {item.url ? (
                  <MediaPreviewImage
                    source={item.url}
                    languageCode={languageCode}
                    alt={item.title || `图片 ${index + 1}`}
                    className="size-full object-cover"
                  />
                ) : (
                  <ImagePlus className="size-5 text-muted-foreground/40" />
                )}
              </div>
              <div className="grid flex-1 gap-2 sm:grid-cols-2">
                <div className="space-y-1">
                  <span className="text-[11px] text-muted-foreground">图片地址 (URL)</span>
                  <Input
                    value={item.url}
                    onChange={(e) => updateItem(index, "url", e.target.value)}
                    placeholder="/images/example.jpg"
                    className="h-8 text-xs"
                  />
                </div>
                <div className="space-y-1">
                  <span className="text-[11px] text-muted-foreground">图片名称/说明</span>
                  <Input
                    value={item.title}
                    onChange={(e) => updateItem(index, "title", e.target.value)}
                    placeholder="如：外观正视图"
                    className="h-8 text-xs"
                  />
                </div>
              </div>
              <div className="flex shrink-0 items-center gap-1">
                <IconButton
                  variant="ghost"
                  size="icon-xs"
                  label="上移"
                  disabled={index === 0}
                  onClick={() => moveItem(index, -1)}
                >
                  <ArrowUp className="size-3.5" />
                </IconButton>
                <IconButton
                  variant="ghost"
                  size="icon-xs"
                  label="下移"
                  disabled={index === photos.length - 1}
                  onClick={() => moveItem(index, 1)}
                >
                  <ArrowDown className="size-3.5" />
                </IconButton>
                <IconButton
                  variant="ghost"
                  size="icon-xs"
                  className="text-destructive hover:text-destructive"
                  label="删除"
                  onClick={() => removeItem(index)}
                >
                  <Trash2 className="size-3.5" />
                </IconButton>
              </div>
            </div>
          ))}
        </div>
      )}

      <MediaPickerDialog
        open={mediaPickerOpen}
        onOpenChange={setMediaPickerOpen}
        title={`选择${field.field_label}图片`}
        description="选择图片后会追加到图集。"
        onSelect={(media) => {
          addItem(media.url, media.original_name || "")
          setMediaPickerOpen(false)
        }}
      />
    </div>
  )
}

function parseMultiValue(raw: any): string[] {
  if (Array.isArray(raw)) return raw.map(String)
  if (typeof raw === "string") {
    const trimmed = raw.trim()
    if (!trimmed) return []
    if (trimmed.startsWith("[") && trimmed.endsWith("]")) {
      try {
        const parsed = JSON.parse(trimmed)
        if (Array.isArray(parsed)) return parsed.map(String)
      } catch {}
    }
    return trimmed.split("\n").map((l) => l.trim()).filter(Boolean)
  }
  return []
}

function MultiValueField({
  field,
  value,
  isRequired,
  isMultiLangActive,
  onChange,
}: {
  field: { field_name: string; field_label: string; description?: string; is_translatable?: boolean }
  value: any
  isRequired: boolean
  isMultiLangActive?: boolean
  onChange: (value: string[]) => void
}) {
  const items = useMemo(() => parseMultiValue(value), [value])

  function updateItem(index: number, val: string) {
    const next = items.map((item, i) => (i === index ? val : item))
    onChange(next)
  }

  function removeItem(index: number) {
    onChange(items.filter((_, i) => i !== index))
  }

  function addItem() {
    onChange([...items, ""])
  }

  return (
    <div className="space-y-2 rounded-md border bg-background/50 p-3 sm:col-span-2">
      <div className="flex items-center justify-between border-b pb-2">
        <div>
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
            isTranslatable={field.is_translatable}
            isMultiLangActive={isMultiLangActive}
          />
          {field.description ? (
            <p className="text-xs text-muted-foreground mt-0.5">{field.description}</p>
          ) : null}
        </div>
        <Button type="button" variant="outline" size="sm" onClick={addItem}>
          <Plus className="size-3.5" />
          添加项
        </Button>
      </div>
      {items.length === 0 ? (
        <p className="py-3 text-center text-xs text-muted-foreground">暂无项目，点击上方“添加项”输入</p>
      ) : (
        <div className="space-y-1.5">
          {items.map((item, index) => (
            <div key={index} className="flex items-center gap-2">
              <span className="w-6 text-center text-xs text-muted-foreground font-mono">{index + 1}.</span>
              <Input
                value={item}
                onChange={(e) => updateItem(index, e.target.value)}
                placeholder={`输入${field.field_label}项目`}
                className="h-8 text-xs flex-1"
              />
              <IconButton
                variant="ghost"
                size="icon-xs"
                className="text-destructive hover:text-destructive"
                label="删除"
                onClick={() => removeItem(index)}
              >
                <Trash2 className="size-3.5" />
              </IconButton>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

function isSystemField(name: string): boolean {
  return [
    "title",
    "code",
    "summary",
    "body",
    "content",
    "cover_image",
    "published_at",
    "source",
    "seo_title",
    "description",
  ].includes(name)
}

function defaultFieldLabel(name: string): string {
  const map: Record<string, string> = {
    title: "信息标题",
    code: "编号/型号",
    summary: "内容摘要",
    body: "正文内容",
    content: "正文内容",
    cover_image: "缩略图",
    published_at: "发布时间",
    source: "信息来源",
    seo_title: "SEO 标题",
    description: "描述",
  }
  return map[name] || name
}

function defaultFieldType(name: string): string {
  if (name === "body" || name === "content") return "editor"
  if (name === "cover_image") return "image"
  if (name === "summary" || name === "description") return "textarea"
  if (name === "published_at") return "date"
  return "text"
}

function SingleImageField({
  label,
  value,
  languageCode,
  isRequired,
  description,
  isTranslatable,
  isMultiLangActive,
  onChange,
}: {
  label: string
  value: string
  languageCode?: string
  isRequired: boolean
  description?: string
  isTranslatable?: boolean
  isMultiLangActive?: boolean
  onChange: (url: string) => void
}) {
  const [uploading, setUploading] = useState(false)
  const [pickerOpen, setPickerOpen] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)

  async function handleUpload(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    e.target.value = ""
    if (!file) return
    setUploading(true)
    try {
      const res = await uploadMedia(file)
      if (res.asset) onChange(res.asset.url)
    } catch (err) {
      showError(err, "图片上传失败")
    } finally {
      setUploading(false)
    }
  }

  return (
    <div className="space-y-2 sm:col-span-2">
      <div className="flex items-center justify-between">
        <FieldLabel
          label={label}
          isRequired={isRequired}
          isTranslatable={isTranslatable}
          isMultiLangActive={isMultiLangActive}
        />
        {description ? <span className="text-xs text-muted-foreground">{description}</span> : null}
      </div>
      <input
        ref={inputRef}
        type="file"
        accept={mediaImageAccept}
        className="hidden"
        onChange={handleUpload}
      />
      <div className="overflow-hidden rounded-lg border bg-muted">
        {value ? (
          <MediaPreviewImage source={value} languageCode={languageCode} alt={label} className="aspect-[3/1] max-h-48 w-full object-contain" />
        ) : (
          <div className="flex aspect-[3/1] max-h-36 items-center justify-center gap-2 text-sm text-muted-foreground">
            <ImagePlus className="size-5" />
            暂未选择{label}
          </div>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" variant="outline" size="sm" onClick={() => inputRef.current?.click()} disabled={uploading}>
          {uploading ? <LoaderCircle className="size-3.5 animate-spin" /> : <Upload className="size-3.5" />}
          {uploading ? "上传中" : `上传${label}`}
        </Button>
        <Button type="button" variant="outline" size="sm" onClick={() => setPickerOpen(true)} disabled={uploading}>
          <Library className="size-3.5" />素材库
        </Button>
        {value ? (
          <IconButton label={`清除${label}`} variant="ghost" size="icon-sm" onClick={() => onChange("")}>
            <X />
          </IconButton>
        ) : null}
      </div>
      <MediaPickerDialog
        open={pickerOpen}
        onOpenChange={setPickerOpen}
        onSelect={(media: MediaAsset) => {
          onChange(media.url)
          setPickerOpen(false)
        }}
      />
    </div>
  )
}

function ContentEditor({
  canReview,
  canManageCommerce,
  content,
  categories,
  models,
  modelFields,
  onSave,
  onCancel,
  saving,
}: {
  canReview: boolean
  canManageCommerce: boolean
  content: ContentInput
  categories: CategoryOption[]
  models: ContentEditorModel[]
  modelFields: ModelField[]
  onSave: (content: ContentInput, action: ContentSaveAction) => void | Promise<void>
  onCancel: () => void
  saving: boolean
}) {
  const { languages, defaultLang, fallbackLang } = useLanguage()
  const { activeSiteId } = useSite()
  const enabledLanguages: Language[] = useMemo(() => {
    const list = languages.filter((l) => l.is_enabled === 1)
    return list.length > 0
      ? list
      : [{ id: 1, code: defaultLang || "zh-CN", name: "默认语言", is_default: 1, is_enabled: 1, is_fallback: 0, is_admin_default: 1, sort_order: 0, path_prefix: "" }]
  }, [languages, defaultLang])

  const [sale, setSale] = useState(() => commerceDraft(content.commerce))
  const [activeTab, setActiveTab] = useState("base")
  const [form, setForm] = useState(content)
  const [translations, setTranslations] = useState<Record<string, ContentTranslationItem>>(() => {
    return buildInitialContentTranslations(content, defaultLang, enabledLanguages)
  })
  const [customError, setCustomError] = useState("")
  const categoryOptions = useMemo(() => flattenCategoryTree(categories).filter((c) => c.page_type !== "link"), [categories])
  const [bodyUploading, setBodyUploading] = useState(false)
  const [pendingGalleryUploads, setPendingGalleryUploads] = useState(0)
  const [pendingAction, setPendingAction] = useState<ContentSaveAction | null>(null)

  useEffect(() => {
    setForm(content)
    setSale(commerceDraft(content.commerce))
    setTranslations(buildInitialContentTranslations(content, defaultLang, enabledLanguages))
  }, [content, defaultLang, enabledLanguages])

  useEffect(() => {
    setTranslations((prev) => {
      let changed = false
      const next = { ...prev }
      for (const lang of enabledLanguages) {
        if (!next[lang.code]) {
          next[lang.code] = {
            title: "",
            summary: "",
            content: "",
            seo_title: "",
            description: "",
            extra_data: {},
            publish_status: "published",
          }
          changed = true
        }
      }
      return changed ? next : prev
    })
  }, [enabledLanguages])

  function update<K extends keyof ContentInput>(key: K, value: ContentInput[K]) {
    setForm((current) => ({ ...current, [key]: value }))
  }

  function updateExtra(field: string, value: any) {
    setForm((current) => ({
      ...current,
      extra_data: {
        ...(current.extra_data || {}),
        [field]: typeof value === "function" ? value(getBaseFieldValue(field, current)) : value,
      },
    }))
  }

  const selectedCategory = categoryOptions.find((c) => c.id === form.category_id)
  const currentModelId = selectedCategory?.model_id || form.model_id || 1
  const currentModel = models.find((m) => m.id === currentModelId) || models[0]
  const coverGalleryField = currentModel?.entry_fields?.find((entry) =>
    entry.cover_source_sites?.split(",").includes(String(activeSiteId)) && modelFields.some((field) =>
      field.table_id === currentModel.table_id && field.field_name === entry.field &&
      field.field_type === "morepic" && field.is_translatable === 0 && field.is_system === 0,
    ),
  )?.field

  const mustFieldSet = useMemo(() => {
    return new Set(currentModel?.must_fields || ["title"])
  }, [currentModel])

  const activeFields = useMemo(() => {
    if (!currentModel) return []
    const tableFields = modelFields.filter((f) => f.table_id === currentModel.table_id)
    const tableFieldMap = new Map(tableFields.map((f) => [f.field_name, f]))

    const checkTranslatable = (fieldName: string, fieldDef?: ModelField) => {
      if (fieldDef?.is_translatable !== undefined) {
        return fieldDef.is_translatable === 1
      }
      return ["title", "summary", "body", "content", "seo_title", "description"].includes(fieldName)
    }

    if (currentModel.entry_fields && currentModel.entry_fields.length > 0) {
      return currentModel.entry_fields.filter((entry) => !(coverGalleryField && entry.field === "cover_image")).map((ef) => {
        const fieldDef = tableFieldMap.get(ef.field)
        return {
          field_name: ef.field,
          field_label: ef.label || fieldDef?.field_label || defaultFieldLabel(ef.field),
          field_type: fieldDef?.field_type || defaultFieldType(ef.field),
          field_options: fieldDef?.field_options || "",
          description: fieldDef?.description || "",
          is_system: fieldDef?.is_system ?? (isSystemField(ef.field) ? 1 : 0),
          is_translatable: checkTranslatable(ef.field, fieldDef),
        }
      })
    }

    return [...tableFields].sort((a, b) => a.sort_order - b.sort_order).map((f) => ({
      field_name: f.field_name,
      field_label: f.field_label,
      field_type: f.field_type,
      field_options: f.field_options,
      description: f.description,
      is_system: f.is_system,
      is_translatable: checkTranslatable(f.field_name, f),
    }))
  }, [currentModel, modelFields, coverGalleryField])

  const baseFields = useMemo(() => {
    return activeFields.filter((f) => !f.is_translatable)
  }, [activeFields])

  const translatableFields = useMemo(() => {
    return activeFields.filter((f) => f.is_translatable)
  }, [activeFields])

  function getBaseFieldValue(fieldName: string, current = form): any {
    if (fieldName === "body" || fieldName === "content") return current.content
    if (fieldName in current && fieldName !== "extra_data") {
      return (current as any)[fieldName] ?? ""
    }
    const value = current.extra_data?.[fieldName]
    if (value === undefined && fieldName === coverGalleryField && current.cover_image) {
      return [{ url: current.cover_image, title: "" }]
    }
    return value ?? ""
  }

  function setBaseFieldValue(fieldName: string, value: any) {
    if (fieldName === "body" || fieldName === "content") {
      update("content", value)
    } else if (fieldName in form && fieldName !== "extra_data") {
      update(fieldName as keyof ContentInput, value)
    } else {
      updateExtra(fieldName, value)
    }
  }

  function updateTranslation(langCode: string, patch: Partial<ContentTranslationItem>) {
    setTranslations((prev) => ({
      ...prev,
      [langCode]: {
        title: "",
        summary: "",
        content: "",
        seo_title: "",
        description: "",
        extra_data: {},
        publish_status: "published",
        ...(prev[langCode] || {}),
        ...patch,
      },
    }))
  }

  function getTranslationFieldValue(langCode: string, fieldName: string): any {
    const t = translations[langCode]
    if (!t) return ""
    if (fieldName === "title") return t.title || ""
    if (fieldName === "summary") return t.summary || ""
    if (fieldName === "body" || fieldName === "content") return t.content || ""
    if (fieldName === "seo_title") return t.seo_title || ""
    if (fieldName === "description") return t.description || ""
    return t.extra_data?.[fieldName] ?? ""
  }

  function setTranslationFieldValue(langCode: string, fieldName: string, value: any) {
    if (fieldName === "title") {
      updateTranslation(langCode, { title: value })
    } else if (fieldName === "summary") {
      updateTranslation(langCode, { summary: value })
    } else if (fieldName === "body" || fieldName === "content") {
      updateTranslation(langCode, { content: value })
    } else if (fieldName === "seo_title") {
      updateTranslation(langCode, { seo_title: value })
    } else if (fieldName === "description") {
      updateTranslation(langCode, { description: value })
    } else {
      setTranslations((prev) => {
        const cur = prev[langCode] || {
          title: "",
          summary: "",
          content: "",
          seo_title: "",
          description: "",
          extra_data: {},
          publish_status: "published",
        }
        return {
          ...prev,
          [langCode]: {
            ...cur,
            extra_data: {
              ...(cur.extra_data || {}),
              [fieldName]: typeof value === "function" ? value(cur.extra_data?.[fieldName]) : value,
            },
          },
        }
      })
    }
  }

  function renderFieldControl(
    field: (typeof activeFields)[number],
    val: any,
    onChange: (val: any) => void,
    isRequired: boolean,
    idPrefix: string,
    placeholderNote?: string,
    languageCode = defaultLang,
  ) {
    const inputId = `${idPrefix}-${field.field_name}`

    if (field.field_type === "morepic") {
      return (
        <MultiImageField
          key={field.field_name}
          field={field}
          value={val}
          isRequired={isRequired}
          useAsCover={field.field_name === coverGalleryField}
          languageCode={languageCode}
          onChange={onChange}
          onUploadingChange={(uploading) => setPendingGalleryUploads((count) => count + (uploading ? 1 : -1))}
        />
      )
    }

    if (field.field_type === "multivalue") {
      return (
        <MultiValueField
          key={field.field_name}
          field={field}
          value={val}
          isRequired={isRequired}
          onChange={onChange}
        />
      )
    }

    if (field.field_type === "image") {
      return (
        <SingleImageField
          key={field.field_name}
          label={field.field_label}
          value={val || ""}
          languageCode={languageCode}
          isRequired={isRequired}
          description={field.description}
          onChange={onChange}
        />
      )
    }

    if (field.field_type === "editor") {
      return (
        <div key={field.field_name} className="space-y-2 sm:col-span-2">
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
            htmlFor={inputId}
          />
          <RichTextEditor
            id={inputId}
            value={val || ""}
            languageCode={languageCode}
            onChange={onChange}
            onUploadingChange={setBodyUploading}
          />
          {field.description ? (
            <p className="text-xs text-muted-foreground">{field.description}</p>
          ) : null}
        </div>
      )
    }

    if (field.field_type === "textarea") {
      return (
        <div key={field.field_name} className="space-y-2 sm:col-span-2">
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
            htmlFor={inputId}
          />
          <Textarea
            id={inputId}
            value={val || ""}
            onChange={(e) => onChange(e.target.value)}
            placeholder={placeholderNote || field.description || `请输入${field.field_label}`}
            className="min-h-20"
            required={isRequired}
          />
        </div>
      )
    }

    if (field.field_type === "select" || field.field_type === "radio") {
      const options = parseFieldOptions(field.field_options)
      return (
        <div key={field.field_name} className="space-y-2">
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
          />
          <Select
            value={val ? String(val) : ""}
            onValueChange={(value) => onChange(value ?? "")}
          >
            <SelectTrigger className="w-full">
              <SelectValue placeholder={`选择${field.field_label}`} />
            </SelectTrigger>
            <SelectContent>
              {options.map((opt) => (
                <SelectItem key={opt.value} value={opt.value}>
                  {opt.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {field.description ? (
            <p className="text-xs text-muted-foreground">{field.description}</p>
          ) : null}
        </div>
      )
    }

    if (field.field_type === "date") {
      return (
        <div key={field.field_name} className="space-y-2">
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
            htmlFor={inputId}
          />
          <Input
            id={inputId}
            type="datetime-local"
            value={dateTimeInput(val || "")}
            onChange={(e) => onChange(dateTimeValue(e.target.value))}
            required={isRequired}
          />
          {field.description ? (
            <p className="text-xs text-muted-foreground">{field.description}</p>
          ) : null}
        </div>
      )
    }

    if (field.field_type === "number") {
      return (
        <div key={field.field_name} className="space-y-2">
          <FieldLabel
            label={field.field_label}
            isRequired={isRequired}
            htmlFor={inputId}
          />
          <Input
            id={inputId}
            type="number"
            value={val ?? ""}
            onChange={(e) => onChange(e.target.value ? Number(e.target.value) : "")}
            placeholder={placeholderNote || field.description || `请输入${field.field_label}`}
            required={isRequired}
          />
          {field.description ? (
            <p className="text-xs text-muted-foreground">{field.description}</p>
          ) : null}
        </div>
      )
    }

    const isFullWidth = field.field_name === "title" || field.field_name === "seo_title"
    return (
      <div key={field.field_name} className={`space-y-2 ${isFullWidth ? "sm:col-span-2" : ""}`}>
        <FieldLabel
          label={field.field_label}
          isRequired={isRequired}
          htmlFor={inputId}
        />
        <Input
          id={inputId}
          type="text"
          value={val || ""}
          onChange={(e) => onChange(e.target.value)}
          placeholder={
            field.field_name === "seo_title"
              ? "用 | 分隔关键词"
              : placeholderNote || field.description || `请输入${field.field_label}`
          }
          required={isRequired}
        />
        {field.description && field.field_name !== "seo_title" ? (
          <p className="text-xs text-muted-foreground">{field.description}</p>
        ) : null}
      </div>
    )
  }

  async function handleSave(action: ContentSaveAction) {
    for (const f of baseFields) {
      if (mustFieldSet.has(f.field_name)) {
        const val = getBaseFieldValue(f.field_name)
        const isEmpty =
          val === undefined ||
          val === null ||
          (Array.isArray(val) ? val.length === 0 : String(val).trim() === "")
        if (isEmpty) {
          setCustomError(`请在基础信息中填写必填字段：${f.field_label}`)
          setActiveTab("base")
          return
        }
      }
    }

    const defaultTrans = translations[defaultLang]
    const defaultTitle = defaultTrans?.title?.trim() || form.title?.trim() || ""
    if (!defaultTitle) {
      setCustomError(`请在默认语言（${enabledLanguages.find((l) => l.code === defaultLang)?.name || defaultLang}）中填写信息标题`)
      setActiveTab(defaultLang)
      return
    }

    for (const f of translatableFields) {
      if (f.field_name !== "title" && mustFieldSet.has(f.field_name)) {
        const val = getTranslationFieldValue(defaultLang, f.field_name)
        const isEmpty =
          val === undefined ||
          val === null ||
          (Array.isArray(val) ? val.length === 0 : String(val).trim() === "")
        if (isEmpty) {
          setCustomError(`请在默认语言中填写必填字段：${f.field_label}`)
          setActiveTab(defaultLang)
          return
        }
      }
    }

    setCustomError("")
    let salePayload: ContentInput["commerce"]
    try { salePayload = canManageCommerce ? commercePayload(sale) : undefined }
    catch (error) { showError(error); setActiveTab("base"); return }
    const payload: ContentInput = {
      ...form,
      visible: action === "publish" ? 1 : content.visible,
      commerce: salePayload,
      title: defaultTitle,
      summary: defaultTrans?.summary ?? form.summary,
      content: defaultTrans?.content ?? form.content,
      seo_title: defaultTrans?.seo_title ?? form.seo_title,
      description: defaultTrans?.description ?? form.description,
      model_id: currentModelId,
      extra_data: {
        ...(form.extra_data || {}),
        ...(defaultTrans?.extra_data || {}),
      },
      translations,
    }
    setPendingAction(action)
    try {
      await onSave(payload, action)
    } finally {
      setPendingAction(null)
    }
  }

  const defaultTitle = translations[defaultLang]?.title?.trim() || form.title?.trim() || ""
  const uploading = bodyUploading || pendingGalleryUploads > 0
  const isSaveDisabled = saving || uploading || !defaultTitle

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DialogHeader className="flex-row flex-wrap items-center justify-between gap-2 border-b px-4 py-3 pr-12">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <DialogTitle>{content.title ? "编辑内容" : "新增内容"}</DialogTitle>
          <Badge variant="outline" className="text-xs font-normal">
            模型：{currentModel?.name || "通用模型"}
          </Badge>
        </div>
        <div className="ml-auto flex flex-wrap items-center justify-end gap-2">
          <Button variant="outline" size="sm" onClick={onCancel} disabled={saving || uploading}>
            取消
          </Button>
          <Button variant={canReview ? "outline" : "default"} size="sm" onClick={() => handleSave("save")} disabled={isSaveDisabled}>
            {pendingAction === "save" ? <LoaderCircle className="animate-spin" /> : null}
            仅保存
          </Button>
          {canReview ? (
            <Button size="sm" onClick={() => handleSave("publish")} disabled={isSaveDisabled}>
              {pendingAction === "publish" ? <LoaderCircle className="animate-spin" /> : null}
              保存并发布
            </Button>
          ) : null}
        </div>
      </DialogHeader>

      <ScrollArea className="min-h-0 flex-1" contentClassName="p-4">
        <div className="space-y-4">
          {customError ? <InlineAlert>{customError}</InlineAlert> : null}

          <Tabs value={activeTab} onValueChange={setActiveTab} className="w-full">
            <ScrollArea orientation="horizontal" className="w-full max-w-full" contentClassName="pb-1">
              <TabsList className="w-max min-w-full justify-start h-9 p-1 bg-muted/60">
                <TabsTrigger value="base" className="flex-none">基础信息</TabsTrigger>
                {enabledLanguages.map((lang) => (
                  <TabsTrigger key={lang.id} value={lang.code} className="flex-none">
                    {lang.name}
                    {lang.code === defaultLang ? " *" : ""}
                    {lang.code === fallbackLang && lang.code !== defaultLang ? " (兜底)" : ""}
                  </TabsTrigger>
                ))}
              </TabsList>
            </ScrollArea>

            <TabsContent value="base" className="space-y-4 pt-2">
              {/* 顶部栏目与模型联动控制 */}
              <div className="rounded-lg border bg-muted/40 p-3.5 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Label className="font-semibold text-sm">所属栏目分类</Label>
                  <span className="text-xs text-muted-foreground">
                    关联模型：<strong className="text-foreground">{currentModel?.name || "默认模型"}</strong> ({activeFields.length} 个字段)
                  </span>
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5 sm:col-span-2">
                    <Select
                      value={String(form.category_id)}
                      onValueChange={(value) => {
                        const catId = Number(value ?? 0)
                        const cat = categoryOptions.find((c) => c.id === catId)
                        setForm((curr) => ({
                          ...curr,
                          category_id: catId,
                          model_id: cat?.model_id || curr.model_id || 1,
                        }))
                      }}
                    >
                      <SelectTrigger className="w-full bg-background">
                        <SelectValue>
                          {(value) => {
                            const selectedID = Number(value ?? 0)
                            if (selectedID <= 0) return "未分类"
                            const found = categoryOptions.find((category) => category.id === selectedID)
                            return found ? formatCategoryName(found) : "选择分类"
                          }}
                        </SelectValue>
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="0">未分类</SelectItem>
                        {categoryOptions.map((category) => (
                          <SelectItem key={category.id} value={String(category.id)}>
                            <span className="whitespace-pre">{"  ".repeat(category.depth)}{formatCategoryName(category)}</span>
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </div>
              </div>

              {/* 基础通用字段（非多语言字段） */}
              {baseFields.length > 0 && (
                <div className="grid gap-5 sm:grid-cols-2">
                  {baseFields.map((field) => {
                    const isRequired = mustFieldSet.has(field.field_name)
                    const val = getBaseFieldValue(field.field_name)
                    return renderFieldControl(
                      field,
                      val,
                      (nextVal) => setBaseFieldValue(field.field_name, nextVal),
                      isRequired,
                      "base",
                    )
                  })}
                </div>
              )}

              <ContentCommerceEditor value={sale} onChange={setSale} categoryEnabled={!!selectedCategory?.commerce_enabled} canManage={canManageCommerce} disabled={!canManageCommerce || saving} />

              {/* 发布与展示属性 */}
              <div className="space-y-3 rounded-lg border p-3.5 bg-card">
                <p className="text-sm font-semibold text-muted-foreground border-b pb-1.5">发布与展示属性</p>
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4 items-center">
                  <div className="space-y-1">
                    <Label htmlFor="content-order">显示排序权重</Label>
                    <Input
                      id="content-order"
                      type="number"
                      min="0"
                      value={form.order_id}
                      onChange={(e) => update("order_id", Number(e.target.value))}
                      placeholder="数字越大越靠前"
                    />
                  </div>
                  <div className="space-y-1">
                    <Label htmlFor="content-route-key">自定义文件名</Label>
                    <Input
                      id="content-route-key"
                      value={form.route_key || ""}
                      onChange={(e) => update("route_key", e.target.value.trim())}
                      placeholder="例如 article、article.html 或 article/index.html"
                    />
                    <p className="text-xs text-muted-foreground">按填写的路径生成文件，支持多级目录。留空时使用内容编号和栏目规则。</p>
                  </div>
                  <div className="rounded-md border p-2.5">
                    <p className="text-sm font-medium">公开状态</p>
                    <p className="text-xs text-muted-foreground">
                      {content.visible === 1 ? "公开" : canReview ? "隐藏" : "隐藏，等待审核人员发布"}
                    </p>
                  </div>
                  <div className="flex items-center justify-between rounded-md border p-2.5">
                    <div>
                      <p className="text-sm font-medium">首页推荐</p>
                      <p className="text-xs text-muted-foreground">主题首页推荐标</p>
                    </div>
                    <Switch
                      checked={form.featured === 1}
                      onCheckedChange={(checked) => update("featured", checked ? 1 : 0)}
                      aria-label="首页推荐"
                    />
                  </div>
                </div>
              </div>
            </TabsContent>

            {enabledLanguages.map((lang) => {
              const isDefault = lang.code === defaultLang
              const fallbackLangName = enabledLanguages.find((l) => l.code === fallbackLang)?.name || fallbackLang
              return (
                <TabsContent key={lang.id} value={lang.code} className="space-y-4 pt-2">
                  <div className="grid gap-5 sm:grid-cols-2">
                    {translatableFields.map((field) => {
                      const isRequired = isDefault && (field.field_name === "title" || mustFieldSet.has(field.field_name))
                      const val = getTranslationFieldValue(lang.code, field.field_name)
                      const placeholderNote = lang.code === fallbackLang
                        ? "留空则保持为空"
                        : `留空将使用兜底语言（${fallbackLangName}）的内容，兜底内容也为空时保持为空`
                      return renderFieldControl(
                        field,
                        val,
                        (nextVal) => setTranslationFieldValue(lang.code, field.field_name, nextVal),
                        isRequired,
                        `lang-${lang.code}`,
                        placeholderNote,
                        lang.code,
                      )
                    })}
                  </div>
                </TabsContent>
              )
            })}
          </Tabs>
        </div>
      </ScrollArea>
    </div>
  )
}

export function ContentPage({ user }: { user: AdminUser }) {
  const { activeSiteId } = useSite()
  const { track } = usePublication()
  const permissions = user.site_permissions?.[activeSiteId] ?? user.permissions
  const allowed = (permission: string) => user.is_super || permissions.includes("*") || permissions.includes(permission)
  const canReview = allowed("content.review")
  // 标题与缩略图是列表的主要编辑入口，权限判断与操作列保持一致。
  const canEditItem = (item: ContentListItem) => allowed("content.edit") && (!item.visible || canReview)
  const [items, setItems] = useState<ContentListItem[]>([])
  const [categories, setCategories] = useState<CategoryOption[]>([])
  const [models, setModels] = useState<ContentEditorModel[]>([])
  const [modelFields, setModelFields] = useState<ModelField[]>([])
  const [query, setQuery] = useState("")
  const [appliedQuery, setAppliedQuery] = useState("")
  const searchInput = useRef<HTMLInputElement>(null)
  const [categoryID, setCategoryID] = useState(0)
  const [visibility, setVisibility] = useState<(typeof visibilityOptions)[number]["value"]>("all")
  const [page, setPage] = useState(1)
  const [total, setTotal] = useState(0)
  const [reload, setReload] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState("")
  const [notice, setNotice] = useState("")
  const [editorOpen, setEditorOpen] = useState(false)
  const [editing, setEditing] = useState<Pick<ContentListItem, "id"> | null>(null)
  const [editingDetail, setEditingDetail] = useState<Content | null>(null)
  const [editorLoading, setEditorLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting, deletingDialog] = useDialogState<ContentListItem>()
  const [deleteSaving, setDeleteSaving] = useState(false)
  const [publishingID, setPublishingID] = useState<number | null>(null)

  const { activeLang, ready: langReady } = useLanguage()

  const categoryOptions = useMemo(() => flattenCategoryTree(categories).filter((c) => c.page_type !== "link"), [categories])

  useEffect(() => {
    getContentEditorSchema().then(({ models, fields }) => {
      setModels(models)
      setModelFields(fields)
    }).catch(() => {
      setModels([])
      setModelFields([])
    })
  }, [])

  useEffect(() => {
    if (!langReady) return
    getCategoryOptions(activeLang).then(setCategories).catch(() => setCategories([]))
  }, [activeLang, langReady])

  useEffect(() => {
    if (!langReady) return
    let active = true
    getContent(page, pageSize, appliedQuery, categoryID, activeLang, true, visibility === "all" ? undefined : visibility)
      .then((response) => {
        if (!active) return
        setTotal(response.total)
        const lastPage = Math.max(1, Math.ceil(response.total / pageSize))
        if (page > lastPage) {
          setPage(lastPage)
          return
        }
        setItems(response.items)
        setError("")
        setLoading(false)
      })
      .catch((loadError) => {
        if (!active) return
        setError(loadError instanceof Error ? loadError.message : "内容加载失败")
        setLoading(false)
      })
    return () => {
      active = false
    }
  }, [appliedQuery, categoryID, visibility, page, activeLang, langReady, reload])

  useEffect(() => {
    const id = Number(new URLSearchParams(window.location.search).get("edit"))
    if (!Number.isSafeInteger(id) || id < 1) return
    setEditing({ id })
    setEditingDetail(null)
    setEditorOpen(true)
  }, [])

  const editingID = editing?.id
  useEffect(() => {
    if (!langReady || !editingID || !editorOpen) return
    let active = true
    setEditorLoading(true)
    getContentItem(editingID, activeLang)
      .then((detail) => {
        if (!active) return
        setEditingDetail(detail)
      })
      .catch((loadError) => {
        if (!active) return
        setError(loadError instanceof Error ? loadError.message : "内容详情加载失败")
        setEditorOpen(false)
      })
      .finally(() => {
        if (active) setEditorLoading(false)
      })
    return () => {
      active = false
    }
  }, [activeLang, langReady, editingID, editorOpen])

  const formContent = useMemo<ContentInput>(() => {
    if (!editingDetail) {
      if (categoryID > 0) {
        const cat = categoryOptions.find((c) => c.id === categoryID)
        return {
          ...emptyContent,
          category_id: categoryID,
          model_id: cat?.model_id || 1,
        }
      }
      return emptyContent
    }
    return {
      commerce: editingDetail.commerce,
      title: editingDetail.title,
      code: editingDetail.code,
      category_id: editingDetail.category_id,
      summary: editingDetail.summary,
      content: editingDetail.content,
      cover_image: editingDetail.cover_image,
      published_at: editingDetail.published_at,
      source: editingDetail.source,
      seo_title: editingDetail.seo_title,
      description: editingDetail.description,
      order_id: editingDetail.order_id,
      featured: editingDetail.featured,
      visible: editingDetail.visible,
      model_id: editingDetail.model_id ?? 1,
      route_key: editingDetail.route_key,
      extra_data: editingDetail.extra_data ?? {},
      translations: editingDetail.translations ?? {},
    }
  }, [editingDetail, categoryID, categoryOptions])

  function applySearch(nextQuery: string) {
    setLoading(true)
    setPage(1)
    setAppliedQuery(nextQuery)
    setReload((current) => current + 1)
  }

  function submitSearch(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    applySearch(query.trim())
  }

  function clearSearch() {
    setQuery("")
    applySearch("")
    searchInput.current?.focus()
  }

  function openNew() {
    setEditing(null)
    setEditingDetail(null)
    setEditorLoading(false)
    setEditorOpen(true)
  }

  function openEdit(item: ContentListItem) {
    setEditing(item)
    setEditingDetail(null)
    setEditorOpen(true)
  }

  function closeEditor(open: boolean) {
    setEditorOpen(open)
  }

  async function save(payload: ContentInput, action: ContentSaveAction) {
    setSaving(true)
    try {
      const publish = action === "publish"
      const result = editing
        ? await updateContent(editing.id, payload, publish, activeLang)
        : await createContent(payload, publish, activeLang)
      if (result.publication) track(result.publication)
      showSuccess(publicationMessage(result, action, payload.visible))
      closeEditor(false)
      setLoading(true)
      if (!editing) setPage(1)
      setReload((current) => current + 1)
    } catch (saveError) {
      showError(saveError, "保存失败")
    } finally {
      setSaving(false)
    }
  }

  async function refreshHTML(item: ContentListItem) {
    if (publishingID !== null) return
    setPublishingID(item.id)
    setError("")
    setNotice("")
    try {
      const report = await publishContent(item.id)
      track(report)
      setNotice(`「${item.title}」HTML 已更新，共生成 ${report.files} 个页面，包含所属栏目、全部父级栏目及首页（所有启用语言）。`)
    } catch (publishError) {
      setError(publishError instanceof Error ? publishError.message : "更新 HTML 失败")
    } finally {
      setPublishingID(null)
    }
  }

  async function confirmDelete() {
    if (!deleting) return
    setDeleteSaving(true)
    try {
      const result = await deleteContent(deleting.id, true)
      if (result.publication) track(result.publication)
      setItems((current) => current.filter((item) => item.id !== deleting.id))
      setTotal((current) => Math.max(0, current - 1))
      if (items.length === 1 && page > 1) setPage(page - 1)
      setNotice(result.publish_started ? "内容已删除，正在生成网站。" : "内容已删除并加入发布队列。")
      setDeleting(null)
    } catch (deleteError) {
      setError(deleteError instanceof Error ? deleteError.message : "删除失败")
    } finally {
      setDeleteSaving(false)
    }
  }

  const totalPages = Math.max(1, Math.ceil(total / pageSize))

  return (
    <div className="space-y-4 lg:flex lg:h-full lg:min-h-0 lg:flex-col lg:space-y-0 lg:gap-4">
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        <IconButton size="icon-sm" label="新增内容" disabled={!allowed("content.add")} onClick={openNew}>
          <Plus aria-hidden="true" />
        </IconButton>
        <form className="flex w-full sm:w-80 max-w-md gap-2" onSubmit={submitSearch}>
          <SearchField
            ref={searchInput}
            size="sm"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onClear={clearSearch}
            aria-label="搜索标题、编号或关键词"
            placeholder="搜索标题、编号或关键词"
          />
          <Button size="sm" type="submit" variant="outline"><Search />搜索</Button>
        </form>
        <Select
          value={String(categoryID)}
          onValueChange={(value) => {
            const nextCategoryID = Number(value ?? 0)
            if (nextCategoryID === categoryID) return
            setLoading(true)
            setPage(1)
            setCategoryID(nextCategoryID)
          }}
        >
          <SelectTrigger size="sm" className="w-full sm:w-48" aria-label="按分类筛选">
            <SelectValue>
              {(value) => {
                const selectedID = Number(value ?? 0)
                if (selectedID <= 0) return "全部分类"
                const found = categoryOptions.find((category) => category.id === selectedID)
                return found ? formatCategoryName(found) : "全部分类"
              }}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="0">全部分类</SelectItem>
            {categoryOptions.map((category) => (
              <SelectItem key={category.id} value={String(category.id)}>
                <span className="whitespace-pre">{"  ".repeat(category.depth)}{formatCategoryName(category)}</span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={visibility}
          items={visibilityOptions}
          onValueChange={(value) => {
            const nextVisibility = value ?? "all"
            if (nextVisibility === visibility) return
            setLoading(true)
            setPage(1)
            setVisibility(nextVisibility)
          }}
        >
          <SelectTrigger size="sm" className="w-full sm:w-36" aria-label="按公开状态筛选">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {visibilityOptions.map(({ value, label }) => (
              <SelectItem key={value} value={value}>{label}</SelectItem>
            ))}
          </SelectContent>
        </Select>
        {/* The list language follows the backend display language; it is switched
            on the 多语言 page so this page has no second switcher. */}
      </div>
      {notice && <p role="status" className="shrink-0 text-sm text-muted-foreground">{notice}</p>}
      {error ? <InlineAlert className="shrink-0">{error}</InlineAlert> : null}
      <PaginatedTable
        className="lg:overflow-hidden"
        page={page}
        totalPages={totalPages}
        total={total}
        pageSize={pageSize}
        loading={loading}
        onPageChange={(nextPage) => { setLoading(true); setPage(nextPage) }}
      >
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="pl-4">标题</TableHead>
                <TableHead>分类</TableHead>
                <TableHead>更新时间</TableHead>
                <TableHead>状态</TableHead>
                <TableHead className="pr-4 text-right">操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {loading ? (
                <TableRow><TableCell colSpan={5} className="h-28 text-center text-muted-foreground"><LoaderCircle className="mx-auto size-5 animate-spin" /></TableCell></TableRow>
              ) : items.length === 0 ? (
                <TableRow><TableCell colSpan={5} className="h-28 text-center text-muted-foreground">没有匹配的内容</TableCell></TableRow>
              ) : items.map((item) => (
                <TableRow key={item.id}>
                  <TableCell className="max-w-[520px] pl-4">
                    <div className="flex min-w-0 items-center gap-3">
                      <button
                        type="button"
                        className="flex size-9 shrink-0 items-center justify-center overflow-hidden rounded-lg bg-muted text-muted-foreground transition enabled:cursor-pointer enabled:hover:ring-2 enabled:hover:ring-primary/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 disabled:cursor-default"
                        onClick={() => openEdit(item)}
                        disabled={!canEditItem(item)}
                        aria-label={`编辑${item.title}`}
                      >
                        {item.cover_image ? <MediaPreviewImage source={item.cover_image} languageCode={activeLang} alt="" className="size-full object-contain" /> : <FileText className="size-4" />}
                      </button>
                      <div className="min-w-0">
                        <div className="flex min-w-0 items-center gap-1">
                          <button
                            type="button"
                            className="min-w-0 truncate text-left font-medium enabled:cursor-pointer enabled:hover:text-primary enabled:hover:underline focus-visible:underline focus-visible:outline-none disabled:cursor-default"
                            onClick={() => openEdit(item)}
                            disabled={!canEditItem(item)}
                          >
                            {item.title}
                          </button>
                          <IconButton
                            variant="ghost"
                            size="icon-sm"
                            className="size-6 text-muted-foreground hover:text-primary"
                            label={!item.visible ? "隐藏内容没有公开页面" : !item.url ? "前台地址暂不可用，请检查语言及路由配置" : `新窗口打开前台页面：${item.title}`}
                            disabled={!item.visible || !item.url}
                            nativeButton={false}
                            render={<a href={item.visible && item.url ? item.url : undefined} target="_blank" rel="noopener noreferrer" />}
                          >
                            <ExternalLink className="size-3.5" />
                          </IconButton>
                        </div>
                        <p className="truncate text-xs text-muted-foreground">{item.code || "无编号"} · #{item.id}</p>
                      </div>
                    </div>
                  </TableCell>
                  <TableCell className="text-muted-foreground">{categoryName(categories, item.category_id)}</TableCell>
                  <TableCell className="text-muted-foreground"><TimeText value={item.updated_at} placeholder="暂无记录" /></TableCell>
                  <TableCell>
                    <div className="flex gap-1.5 text-xs">
                      <span>{item.visible ? "公开" : "隐藏"}</span>
                      {item.featured ? <span className="text-muted-foreground">推荐</span> : null}
                    </div>
                  </TableCell>
                  <TableCell className="pr-4 text-right">
                    <div className="flex justify-end gap-1">
                      {allowed("publish") ? (
                        <IconButton
                          variant="ghost"
                          size="icon-sm"
                          disabled={publishingID !== null}
                          onClick={() => refreshHTML(item)}
                          label="更新此内容、所属栏目、全部父级栏目及首页（所有启用语言）"
                          aria-label={`更新「${item.title}」的 HTML`}
                        >
                          {publishingID === item.id ? <LoaderCircle className="animate-spin" /> : <RefreshCw />}
                        </IconButton>
                      ) : null}
                      <IconButton disabled={!allowed("content.delete")} variant="ghost" size="icon-sm" className="text-destructive hover:text-destructive" onClick={() => setDeleting(item)} label={`删除${item.title}`}><Trash2 /></IconButton>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
      </PaginatedTable>

      <Dialog open={editorOpen} onOpenChange={closeEditor} onOpenChangeComplete={(open) => {
        if (!open) {
          setEditing(null)
          setEditingDetail(null)
        }
      }}>
        <DialogContent className="flex h-[calc(100dvh-3rem)] max-h-[calc(100dvh-3rem)] w-full flex-col gap-0 overflow-hidden rounded-xl p-0 sm:max-w-[min(96rem,calc(100vw-2rem))] max-sm:inset-0 max-sm:h-dvh max-sm:max-h-none max-sm:max-w-none max-sm:translate-x-0 max-sm:translate-y-0 max-sm:rounded-none">
          {editorLoading ? (
            <>
              <DialogHeader className="border-b px-4 py-3 pr-12">
                <DialogTitle>编辑内容</DialogTitle>
                <DialogDescription>正在加载内容。</DialogDescription>
              </DialogHeader>
              <div className="flex flex-1 items-center justify-center text-muted-foreground">
                <LoaderCircle className="size-5 animate-spin" />
              </div>
            </>
          ) : <ContentEditor canManageCommerce={allowed("payments")} canReview={canReview} key={`${editing?.id ?? "new"}-${activeLang}`} content={formContent} categories={categories} models={models} modelFields={modelFields} onSave={save} onCancel={() => closeEditor(false)} saving={saving} />}
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        {...deletingDialog}
        onOpenChange={(open) => { if (!open) setDeleting(null) }}
        title="删除内容"
        description={deleting ? `确定删除“${deleting.title}”吗？删除后公开详情页和列表链接都会移除。` : "确认删除这条内容吗？"}
        confirmLabel="确认删除"
        pending={deleteSaving}
        onConfirm={confirmDelete}
      />
    </div>
  )
}
