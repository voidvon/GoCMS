import { useDialogState } from "@/lib/use-dialog-state"
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react"
import {
  ChevronDown,
  ChevronRight,
  FolderTree,
  Languages,
  LoaderCircle,
  Plus,
  Trash2,
} from "lucide-react"

import {
  createCategory,
  deleteCategory,
  getCategories,
  getCategoryItem,
  getCategoryEditorOptions,
  updateCategory,
  type AdminUser,
  type CategoryInput,
  type CategoryItem,
  type CategoryTranslationItem,
  type Language,
  type SaveResponse,
  type CategoryModelOption,
  type ThemeFile,
  type ThemeTemplateGroup,
} from "@/lib/api"
import { useLanguage } from "@/lib/language-context"
import { useSite } from "@/lib/site-context"
import { Switch } from "@/components/ui/switch"
import { buildCategoryTree, flattenCategoryTree, formatCategoryName, type CategoryNode } from "@/lib/category-tree"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Textarea } from "@/components/ui/textarea"
import { ConfirmDialog, IconButton, InlineAlert } from "@/components/app/app-ui"
import { showError, showSuccess } from "@/components/app/admin-notifications"
import { cn } from "@/lib/utils"
import { ScrollArea } from "@/components/ui/scroll-area"

function buildInitialCategoryTranslations(
  category: CategoryInput,
  defaultLang: string,
  availableLanguages: Array<{ code: string }>,
): Record<string, CategoryTranslationItem> {
  const source = category.translations || {}
  const output: Record<string, CategoryTranslationItem> = {}

  for (const [code, item] of Object.entries(source)) {
    output[code] = {
      name: item.name || "",
      seo_title: item.seo_title || "",
      description: item.description || "",
      cover_content: item.cover_content || "",
      link_url: item.link_url || "",
    }
  }

  for (const lang of availableLanguages) {
    if (source[lang.code]) {
      output[lang.code] = {
        name: source[lang.code].name || "",
        seo_title: source[lang.code].seo_title || "",
        description: source[lang.code].description || "",
        cover_content: source[lang.code].cover_content || "",
        link_url: source[lang.code].link_url || "",
      }
    } else {
      output[lang.code] = {
        name: "",
        seo_title: "",
        description: "",
        cover_content: "",
        link_url: "",
      }
    }
  }

  // Preserve stored empty fields instead of copying rendered fallback values.
  if (Object.keys(source).length > 0 || (category.lang && category.lang !== defaultLang)) return output

  output[defaultLang] = {
    name: category.name || "",
    seo_title: category.seo_title || "",
    description: category.description || "",
    cover_content: category.cover_content || "",
    link_url: category.link_url || "",
  }

  return output
}

const emptyCategory: CategoryInput = {
  commerce_enabled: false,
  name: "",
  parent_id: 0,
  order_id: 0,
  list_page_size: 14,
  page_type: "list",
  nav_position: "main",
  list_path: "category",
  list_file_pattern: "{id}.html",
  list_template: "category_list.html",
  cover_template: "category_cover.html",
  detail_path: "content",
  detail_file_pattern: "{id}.html",
  detail_template: "content_detail.html",
  model_id: 1,
  link_url: "",
}

// Groups suggest defaults; administrators may bind any installed template.
function preferTemplates(preferred: ThemeFile[], all: ThemeFile[]) {
  const paths = new Set(preferred.map((file) => file.path))
  return [...preferred, ...all.filter((file) => !paths.has(file.path))]
}

function getCoverTemplates(templateGroups: ThemeTemplateGroup[], templateFiles: ThemeFile[]) {
  const group = templateGroups.find((g) => g.key === "cover")
  if (group?.files && group.files.length > 0) {
    return preferTemplates(group.files, templateFiles)
  }
  const matching = templateFiles.filter((f) => f.path.toLowerCase().includes("cover"))
  if (matching.length > 0) {
    return preferTemplates(matching, templateFiles)
  }
  return templateFiles.length ? templateFiles : [{ path: "category_cover.html", size: 0, modified_at: "" }]
}

function getListTemplates(templateGroups: ThemeTemplateGroup[], templateFiles: ThemeFile[]) {
  const group = templateGroups.find((g) => g.key === "list")
  if (group?.files && group.files.length > 0) {
    return preferTemplates(group.files, templateFiles)
  }
  const matching = templateFiles.filter((f) => {
    const p = f.path.toLowerCase()
    return p.includes("list") || p.includes("sort")
  })
  if (matching.length > 0) {
    return preferTemplates(matching, templateFiles)
  }
  return templateFiles.length ? templateFiles : [{ path: "category_list.html", size: 0, modified_at: "" }]
}

function defaultListPath(_parentID: number, parent?: CategoryItem) {
  if (parent?.list_path) return parent.list_path
  return "category"
}

function defaultListTemplate(parent?: CategoryItem, templateGroups: ThemeTemplateGroup[] = [], templateFiles: ThemeFile[] = []) {
  if (parent?.list_template) return parent.list_template
  const lists = getListTemplates(templateGroups, templateFiles)
  return lists[0]?.path || "category_list.html"
}

function defaultCoverTemplate(parent?: CategoryItem, templateGroups: ThemeTemplateGroup[] = [], templateFiles: ThemeFile[] = []) {
  if (parent?.cover_template) return parent.cover_template
  const covers = getCoverTemplates(templateGroups, templateFiles)
  return covers[0]?.path || "category_cover.html"
}

function defaultDetailPath(_listPath: string, parent?: CategoryItem) {
  return parent?.detail_path || "content"
}

function defaultDetailTemplate(_listPath: string, parent?: CategoryItem) {
  return parent?.detail_template || "content_detail.html"
}

function publicationMessage(result: SaveResponse, action: string) {
  if (!result.publication) return `${action}已保存，发布后会更新公开网站。`
  return result.publish_started
    ? `${action}已保存，正在生成网站；请在网站发布中查看结果。`
    : `${action}已保存并加入发布队列，将在当前任务完成后自动生成。`
}

function categoryInput(category: CategoryItem, templateGroups: ThemeTemplateGroup[] = [], templateFiles: ThemeFile[] = []): CategoryInput {
  const coverTemplates = getCoverTemplates(templateGroups, templateFiles)
  const isCoverValid = coverTemplates.some((f) => f.path === category.cover_template)
  const coverTemplate = isCoverValid && category.cover_template
    ? category.cover_template
    : (coverTemplates[0]?.path || "category_cover.html")

  const listTemplates = getListTemplates(templateGroups, templateFiles)
  const isListValid = listTemplates.some((f) => f.path === category.list_template)
  const listTemplate = isListValid && category.list_template
    ? category.list_template
    : (listTemplates[0]?.path || "category_list.html")

  return {
    name: category.name,
    commerce_enabled: category.commerce_enabled ?? false,
    parent_id: category.parent_id,
    order_id: category.order_id,
    route_id: category.route_id,
    list_page_size: category.list_page_size,
    page_type: category.page_type || "list",
    list_path: category.list_path,
    list_file_pattern: category.list_file_pattern,
    list_template: listTemplate,
    cover_template: coverTemplate,
    detail_path: category.detail_path,
    detail_file_pattern: category.detail_file_pattern,
    detail_template: category.detail_template,
    model_id: category.model_id || 1,
    link_url: category.link_url || "",
    nav_position: category.nav_position || "main",
    seo_title: category.seo_title || "",
    description: category.description || "",
    cover_content: category.cover_content || "",
    translations: category.translations || {},
  }
}

type CategoryRowProps = {
  node: CategoryNode
  depth: number
  expanded: boolean
  selected: boolean
  onToggle: () => void
  onAddChild: () => void
  onSelect: () => void
  onDelete: () => void
}

function CategoryRow({
  node,
  depth,
  expanded,
  selected,
  onToggle,
  onAddChild,
  onSelect,
  onDelete,
}: CategoryRowProps) {
  const hasChildren = node.children.length > 0
  const hasName = Boolean(node.name?.trim())
  const displayName = formatCategoryName(node)

  return (
    <div
      className={cn(
        "flex min-h-14 items-center gap-2 border-b px-3 py-2 last:border-b-0",
        selected ? "bg-accent/60" : "hover:bg-muted/50",
      )}
      style={{ paddingLeft: `${12 + depth * 24}px` }}
    >
      <div className="flex size-7 shrink-0 items-center justify-center">
        {hasChildren ? (
          <IconButton variant="ghost" size="icon-sm" label={expanded ? "收起子分类" : "展开子分类"} onClick={onToggle}>
            {expanded ? <ChevronDown /> : <ChevronRight />}
          </IconButton>
        ) : (
          <span className="size-1.5 rounded-full bg-border" aria-hidden="true" />
        )}
      </div>
      <button
        type="button"
        className="flex min-w-0 flex-1 items-center gap-2 rounded-md text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
        aria-pressed={selected}
        onClick={onSelect}
      >
        <FolderTree className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5 truncate text-sm font-medium">
            <span className={cn("truncate", !hasName && "italic text-muted-foreground")}>{displayName}</span>
            {!hasName ? (
              <span className="rounded border border-amber-500/30 bg-amber-500/10 px-1 py-0.2 text-[10px] font-normal text-amber-600">
                未翻译
              </span>
            ) : null}
            {node.is_fallback ? (
              <span className="rounded border border-amber-500/30 bg-amber-500/10 px-1 py-0.2 text-[10px] font-normal text-amber-600">
                兜底
              </span>
            ) : null}
          </span>
          <span className="block truncate text-xs text-muted-foreground">
            {node.nav_position && node.nav_position !== "main" ? (
              <span className="mr-1.5 rounded border border-blue-500/30 bg-blue-500/10 px-1 py-0.2 text-[10px] text-blue-600">
                {node.nav_position === "top"
                  ? "顶部副导航"
                  : node.nav_position === "footer"
                    ? "底部页脚导航"
                    : "隐藏导航"}
              </span>
            ) : null}
            {node.page_type === "link"
              ? `链接跳转 · ${node.link_url || "#"} · 排序 ${node.order_id} · #${node.route_id}`
              : `${node.content_count} 条直接内容 · ${node.page_type === "cover" ? "封面式" : "列表式"} · 排序 ${node.order_id} · #${node.route_id}`}
          </span>
        </span>
      </button>
      <div className="flex shrink-0 items-center gap-1">
        <IconButton variant="ghost" size="icon-sm" label={`在${displayName}下新增子分类`} onClick={onAddChild}>
          <Plus />
        </IconButton>
        <IconButton
          variant="ghost"
          size="icon-sm"
          className="text-destructive hover:text-destructive"
          label={`删除${displayName}`}
          onClick={onDelete}
        >
          <Trash2 />
        </IconButton>
      </div>
    </div>
  )
}

export function CategoriesPage({ user }: { user: AdminUser }) {
  const { activeSiteId } = useSite()
  const permissions = user.site_permissions?.[activeSiteId] ?? user.permissions
  const canManageCommerce = user.is_super || permissions.includes("*") || permissions.includes("payments")
  const [categories, setCategories] = useState<CategoryItem[]>([])
  const [models, setModels] = useState<CategoryModelOption[]>([])
  const [templateFiles, setTemplateFiles] = useState<ThemeFile[]>([])
  const [templateGroups, setTemplateGroups] = useState<ThemeTemplateGroup[]>([])
  const [loading, setLoading] = useState(true)
  const [templatesLoading, setTemplatesLoading] = useState(true)
  const [error, setError] = useState("")
  const [expanded, setExpanded] = useState<Set<number>>(new Set())
  const [editorActive, setEditorActive] = useState(false)
  const [detailLoading, setDetailLoading] = useState(false)
  const detailReqRef = useRef(0)
  const [editing, setEditing] = useState<CategoryItem | null>(null)
  const [form, setForm] = useState<CategoryInput>(emptyCategory)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting, deletingDialog] = useDialogState<CategoryItem>()
  const [deleteSaving, setDeleteSaving] = useState(false)

  const { languages, defaultLang, fallbackLang, activeLang, ready: langReady } = useLanguage()

  const enabledLanguages: Language[] = useMemo(() => {
    const list = languages.filter((l) => l.is_enabled === 1)
    return list.length > 0
      ? list
      : [{ id: 1, code: defaultLang || "zh-CN", name: "默认语言", is_default: 1, is_enabled: 1, is_fallback: 0, is_admin_default: 1, sort_order: 0, path_prefix: "" }]
  }, [languages, defaultLang])

  const [categoryActiveTab, setCategoryActiveTab] = useState("base")
  const [translations, setTranslations] = useState<Record<string, CategoryTranslationItem>>({})

  function updateTranslation(langCode: string, patch: Partial<CategoryTranslationItem>) {
    setTranslations((prev) => ({
      ...prev,
      [langCode]: {
        name: "",
        seo_title: "",
        description: "",
        cover_content: "",
        link_url: "",
        ...(prev[langCode] || {}),
        ...patch,
      },
    }))
  }

  useEffect(() => {
    setTranslations((prev) => {
      let changed = false
      const next = { ...prev }
      for (const lang of enabledLanguages) {
        if (!next[lang.code]) {
          next[lang.code] = {
            name: "",
            seo_title: "",
            description: "",
            cover_content: "",
            link_url: "",
          }
          changed = true
        }
      }
      return changed ? next : prev
    })
  }, [enabledLanguages])

  const tree = useMemo(() => buildCategoryTree(categories), [categories])
  const parentOptions = useMemo(() => flattenCategoryTree(categories, editing?.id), [categories, editing?.id])

  async function refreshCategories() {
    const nextCategories = await getCategories(activeLang)
    setCategories(nextCategories)
    setExpanded((current) => {
      const availableIDs = new Set(nextCategories.map((category) => category.id))
      return new Set([...current].filter((categoryID) => availableIDs.has(categoryID)))
    })
    return nextCategories
  }

  useEffect(() => {
    let active = true
    setTemplatesLoading(true)
    getCategoryEditorOptions()
      .then(({ models, template_files, template_groups }) => {
        if (!active) return
        setModels(models)
        setTemplateFiles(template_files)
        setTemplateGroups(template_groups)
      })
      .catch((loadError) => {
        if (active) setError(loadError instanceof Error ? loadError.message : "模板选项加载失败")
      })
      .finally(() => {
        if (active) setTemplatesLoading(false)
      })
    return () => {
      active = false
    }
  }, [activeSiteId])

  useEffect(() => {
    if (!langReady) return
    let active = true
    setLoading(true)
    getCategories(activeLang)
      .then((nextCategories) => {
        if (!active) return
        setCategories(nextCategories)
        setError("")
      })
      .catch((loadError) => {
        if (active) setError(loadError instanceof Error ? loadError.message : "分类加载失败")
      })
      .finally(() => {
        if (active) setLoading(false)
      })
    return () => {
      active = false
    }
  }, [activeLang, activeSiteId, langReady])

  function update<K extends keyof CategoryInput>(key: K, value: CategoryInput[K]) {
    setForm((current) => ({ ...current, [key]: value }))
  }

  function updatePageType(value: string) {
    const pageType = value === "cover" ? "cover" : value === "link" ? "link" : "list"
    setForm((current) => {
      const coverTemplates = getCoverTemplates(templateGroups, templateFiles)
      const isCurrentCoverValid = coverTemplates.some((f) => f.path === current.cover_template)
      const nextCoverTemplate = isCurrentCoverValid && current.cover_template
        ? current.cover_template
        : (coverTemplates[0]?.path || "category_cover.html")

      const listTemplates = getListTemplates(templateGroups, templateFiles)
      const isCurrentListValid = listTemplates.some((f) => f.path === current.list_template)
      const nextListTemplate = isCurrentListValid && current.list_template
        ? current.list_template
        : (listTemplates[0]?.path || "category_list.html")

      return {
        ...current,
        page_type: pageType,
        cover_template: nextCoverTemplate,
        list_template: nextListTemplate,
        list_path: pageType === "cover" ? current.list_path : (!current.list_path ? "category" : current.list_path),
        list_file_pattern: pageType === "list" && !current.list_file_pattern.trim() ? "{id}.html" : current.list_file_pattern,
      }
    })
  }

  function templateOptions(current: string, dimension: string) {
    let relevant: ThemeFile[]
    if (dimension === "cover") {
      relevant = getCoverTemplates(templateGroups, templateFiles)
    } else if (dimension === "list") {
      relevant = getListTemplates(templateGroups, templateFiles)
    } else {
      const files = templateGroups.find((group) => group.key === dimension)?.files
      relevant = files && files.length > 0 ? preferTemplates(files, templateFiles) : templateFiles
    }
    if (relevant.some((file) => file.path === current)) return relevant
    return current
      ? [{ path: current, size: 0, modified_at: "" }, ...relevant]
      : relevant
  }

  function openNew(parentID = 0) {
    detailReqRef.current += 1
    setDetailLoading(false)
    const parent = categories.find((category) => category.id === parentID)
    const listPath = defaultListPath(parentID, parent)
    setEditing(null)
    setCategoryActiveTab("base")
    const initial: CategoryInput = {
      ...emptyCategory,
      parent_id: parentID,
      list_path: listPath,
      list_template: defaultListTemplate(parent, templateGroups, templateFiles),
      cover_template: defaultCoverTemplate(parent, templateGroups, templateFiles),
      detail_path: defaultDetailPath(listPath, parent),
      detail_template: defaultDetailTemplate(listPath, parent),
    }
    setForm(initial)
    setTranslations(buildInitialCategoryTranslations(initial, defaultLang, enabledLanguages))
    setEditorActive(true)
  }

  function openEdit(category: CategoryItem) {
    const reqID = ++detailReqRef.current
    setEditing(category)
    setCategoryActiveTab("base")
    setEditorActive(true)
    setDetailLoading(true)
    getCategoryItem(category.id, activeLang)
      .then((detail) => {
        if (detailReqRef.current !== reqID) return
        setEditing(detail)
        setForm(categoryInput(detail, templateGroups, templateFiles))
        setTranslations(buildInitialCategoryTranslations(detail, defaultLang, enabledLanguages))
        setError("")
      })
      .catch((loadError) => {
        if (detailReqRef.current !== reqID) return
        showError(loadError, "读取栏目详情失败")
        closeEditor()
      })
      .finally(() => {
        if (detailReqRef.current === reqID) {
          setDetailLoading(false)
        }
      })
  }

  function closeEditor() {
    detailReqRef.current += 1
    setDetailLoading(false)
    setEditorActive(false)
    setEditing(null)
    setForm(emptyCategory)
    setTranslations({})
    setCategoryActiveTab("base")
  }

  async function save(publish = false) {
    const defaultName = translations[defaultLang]?.name?.trim() || form.name.trim()
    if (!defaultName) {
      setError(`请在默认语言（${enabledLanguages.find((l) => l.code === defaultLang)?.name || defaultLang}）中填写分类名称`)
      setCategoryActiveTab(defaultLang)
      return
    }
    setSaving(true)
    setError("")
    try {
      const defaultLink = translations[defaultLang]?.link_url !== undefined ? translations[defaultLang].link_url : form.link_url
      const payload: CategoryInput = {
        ...form,
        commerce_enabled: canManageCommerce ? form.commerce_enabled : undefined,
        name: defaultName,
        seo_title: translations[defaultLang]?.seo_title ?? form.seo_title,
        description: translations[defaultLang]?.description ?? form.description,
        cover_content: translations[defaultLang]?.cover_content ?? form.cover_content,
        link_url: defaultLink,
        translations,
      }
      const result = editing
        ? await updateCategory(editing.id, payload, publish, defaultLang)
        : await createCategory(payload, publish, defaultLang)
      showSuccess(publicationMessage(result, "栏目"))
      const nextCategories = await refreshCategories()
      if (editing) {
        if (nextCategories.some((category) => category.id === editing.id)) {
          const updated = await getCategoryItem(editing.id, activeLang)
          setEditing(updated)
          setForm(categoryInput(updated, templateGroups, templateFiles))
          setTranslations(buildInitialCategoryTranslations(updated, defaultLang, enabledLanguages))
          setEditorActive(true)
        } else {
          closeEditor()
        }
      } else {
        closeEditor()
      }
    } catch (saveError) {
      showError(saveError, "分类保存失败")
    } finally {
      setSaving(false)
    }
  }

  async function confirmDelete() {
    if (!deleting) return
    setDeleteSaving(true)
    setError("")
    try {
      const result = await deleteCategory(deleting.id, true)
      showSuccess(result.publication
        ? (result.publish_started ? "栏目已删除，正在生成网站。" : "栏目已删除并加入发布队列。")
        : "栏目已删除，发布后会更新公开网站。")
      setDeleting(null)
      if (editing?.id === deleting.id) closeEditor()
      await refreshCategories()
    } catch (deleteError) {
      setError(deleteError instanceof Error ? deleteError.message : "分类删除失败")
    } finally {
      setDeleteSaving(false)
    }
  }

  function toggle(categoryID: number) {
    setExpanded((current) => {
      const next = new Set(current)
      if (next.has(categoryID)) next.delete(categoryID)
      else next.add(categoryID)
      return next
    })
  }

  function renderNodes(nodes: CategoryNode[], depth = 0): ReactNode[] {
    return nodes.flatMap((node) => [
      <CategoryRow
        key={node.id}
        node={node}
        depth={depth}
        expanded={expanded.has(node.id)}
        selected={editing?.id === node.id}
        onToggle={() => toggle(node.id)}
        onAddChild={() => {
          setExpanded((current) => new Set(current).add(node.id))
          openNew(node.id)
        }}
        onSelect={() => openEdit(node)}
        onDelete={() => setDeleting(node)}
      />,
      ...(expanded.has(node.id) ? renderNodes(node.children, depth + 1) : []),
    ])
  }

  return (
    <div className="space-y-4 lg:flex lg:h-full lg:min-h-0 lg:flex-col lg:space-y-0 lg:gap-4">
      {error ? <InlineAlert className="shrink-0">{error}</InlineAlert> : null}

      <div className="grid gap-4 lg:min-h-0 lg:flex-1 lg:grid-cols-[minmax(280px,0.85fr)_minmax(0,1.6fr)]">
        <section className="min-w-0 overflow-hidden rounded-xl border bg-card text-card-foreground lg:flex lg:h-full lg:min-h-0 lg:flex-col">
          <div className="flex h-12 shrink-0 items-center border-b px-4">
            <div className="flex items-center gap-3">
              <h2 className="text-base font-medium leading-snug">栏目树</h2>
              <Button size="sm" onClick={() => openNew()}><Plus />新增顶级栏目</Button>
            </div>
          </div>
          <div className="min-h-0 flex-1">
            {loading ? (
              <div className="flex h-36 items-center justify-center text-muted-foreground"><LoaderCircle className="size-5 animate-spin" /></div>
            ) : tree.length === 0 ? (
              <div className="flex h-36 flex-col items-center justify-center gap-3 text-sm text-muted-foreground">
                <FolderTree className="size-6" />
                <span>还没有栏目</span>
              </div>
            ) : (
              <ScrollArea className="h-full" orientation="both">
                {renderNodes(tree)}
              </ScrollArea>
            )}
          </div>
        </section>

        <section className="min-w-0 overflow-hidden rounded-xl border bg-card text-card-foreground lg:flex lg:h-full lg:min-h-0 lg:flex-col">
          {editorActive ? (
            detailLoading ? (
              <div className="flex h-64 flex-1 items-center justify-center text-muted-foreground">
                <LoaderCircle className="size-5 animate-spin" />
              </div>
            ) : (
            <>
              <Tabs value={categoryActiveTab} onValueChange={setCategoryActiveTab} className="flex min-h-0 flex-1 flex-col w-full gap-0">
                <div className="flex h-12 shrink-0 items-center border-b bg-muted/30 px-4">
                  <ScrollArea orientation="horizontal" className="w-full max-w-full">
                    <TabsList className="h-8 w-max min-w-full justify-start p-1">
                      <TabsTrigger className="flex-none" value="base">基础数据</TabsTrigger>
                      {enabledLanguages.map((lang) => (
                        <TabsTrigger className="flex-none" key={lang.id} value={lang.code}>
                          {lang.name}
                          {lang.code === defaultLang ? " *" : ""}
                          {lang.code === fallbackLang && lang.code !== defaultLang ? " (兜底)" : ""}
                        </TabsTrigger>
                      ))}
                    </TabsList>
                  </ScrollArea>
                </div>

                <TabsContent value="base" className="flex min-h-0 flex-1 flex-col mt-0">
                  <ScrollArea className="min-h-0 w-full flex-1 lg:h-0">
                    <div className="grid gap-5 px-4 py-5 sm:grid-cols-2">
                    <div className="space-y-2">
                      <Label>父分类</Label>
                      <Select value={String(form.parent_id)} onValueChange={(value) => update("parent_id", Number(value ?? 0))}>
                        <SelectTrigger className="w-full">
                          <SelectValue>
                            {(value) => {
                              const selectedID = Number(value ?? 0)
                              if (selectedID <= 0) return "顶级栏目"
                              const selected = parentOptions.find((category) => category.id === selectedID)
                              return selected ? formatCategoryName(selected) : "选择父分类"
                            }}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="0">顶级栏目</SelectItem>
                          {parentOptions.map((category) => (
                            <SelectItem key={category.id} value={String(category.id)}>
                              <span className="whitespace-pre">{"  ".repeat(category.depth)}{formatCategoryName(category)}</span>
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="space-y-2">
                      <Label>栏目类型</Label>
                      <Select value={form.page_type} onValueChange={(value) => updatePageType(value ?? "list")}>
                        <SelectTrigger className="w-full">
                          <SelectValue placeholder="选择栏目类型">
                            {(value) => (value === "cover" ? "封面式" : value === "link" ? "链接跳转" : "列表式")}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="list">列表式</SelectItem>
                          <SelectItem value="cover">封面式</SelectItem>
                          <SelectItem value="link">链接跳转</SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="space-y-2 rounded-lg border p-3 sm:col-span-2"><div className="flex items-center justify-between gap-3"><Label htmlFor="category-commerce-enabled">允许本分类内容在线销售</Label><Switch id="category-commerce-enabled" disabled={!canManageCommerce || saving || form.page_type === "link"} checked={!!form.commerce_enabled} onCheckedChange={(enabled) => update("commerce_enabled", enabled)} /></div><p className="text-xs text-muted-foreground">规格可直接在内容编辑中配置，无需开启销售。开启本开关后，已启用销售的内容才允许购买；子分类需分别开启。关闭后停止新订单购买，保留规格、销售配置及历史订单。</p>{!canManageCommerce && <p className="text-xs text-muted-foreground">修改此配置需要“支付与交易管理”权限。</p>}</div>
                    <div className="space-y-2">
                      <Label>导航显示位置</Label>
                      <div className="flex flex-wrap gap-4">{[["main","主导航"],["top","顶部副导航"],["footer","底部页脚导航"]].map(([key,label]) => <label key={key} className="flex items-center gap-2"><input type="checkbox" checked={(form.nav_position || "main").split(",").includes(key)} onChange={(e) => { const s = new Set((form.nav_position || "main").split(",")); e.target.checked ? s.add(key) : s.delete(key); update("nav_position", Array.from(s).filter(Boolean).join(",") || "none") }} />{label}</label>)}</div>
                      <p className="text-xs text-muted-foreground">控制该栏目在模板 navigation 标签中的输出归属。</p>
                    </div>
                    <div className="space-y-2">
                      <Label htmlFor="category-order">排序值</Label>
                      <Input id="category-order" type="number" min="0" value={form.order_id} onChange={(event) => update("order_id", Number(event.target.value))} />
                      <p className="text-xs text-muted-foreground">数值越小越靠前。</p>
                    </div>
                    <div className="space-y-2">
                      <Label htmlFor="category-route-id">自定义路由编号 (Route ID)</Label>
                      <Input
                        id="category-route-id"
                        type="number"
                        min="0"
                        value={form.route_id || ""}
                        onChange={(event) => update("route_id", Number(event.target.value))}
                        placeholder="默认自增ID (如 1)"
                      />
                      <p className="text-xs text-muted-foreground">用于生成如 /valve/1.html 的分类列表文件名，便于旧站精准匹配。</p>
                    </div>
                    {form.page_type === "link" ? (
                      <div className="space-y-2 sm:col-span-2">
                        <Label htmlFor="category-link-url">默认跳转链接 (URL)</Label>
                        <Input
                          id="category-link-url"
                          value={form.link_url || ""}
                          onChange={(event) => {
                            const val = event.target.value
                            update("link_url", val)
                            updateTranslation(defaultLang, { link_url: val })
                          }}
                          placeholder="/ 或 https://... 或 #"
                        />
                        <p className="text-xs text-muted-foreground">
                          用于导航菜单点击后直接跳转。支持站内相对路径（如 / 或 /about.html）或完整外部链接（如 https://...）。
                        </p>
                      </div>
                    ) : (
                      <>
                        <div className="space-y-2">
                          <Label>所属系统模型</Label>
                          <Select
                            value={String(form.model_id ?? 1)}
                            onValueChange={(value) => update("model_id", Number(value ?? 1))}
                            disabled={Boolean(editing)}
                          >
                            <SelectTrigger className="w-full" disabled={Boolean(editing)}>
                              <SelectValue>
                                {(value) => {
                                  const selectedID = Number(value ?? 0)
                                  const m = models.find((model) => model.id === selectedID)
                                  return m ? `${m.name} (${m.table_name || `表ID ${m.table_id}`})` : "选择系统模型"
                                }}
                              </SelectValue>
                            </SelectTrigger>
                            <SelectContent>
                              {models.map((model) => (
                                <SelectItem key={model.id} value={String(model.id)}>
                                  {model.name} ({model.table_name || `表ID ${model.table_id}`})
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          <p className="text-xs text-muted-foreground">
                            {editing
                              ? "已创建栏目的系统模型已锁定不可变更，以保障内容数据表一致性。"
                              : "新建栏目时选择对应数据模型，创建后不可更改。"}
                          </p>
                        </div>
                        {form.page_type === "list" ? (
                          <div className="space-y-2">
                            <Label htmlFor="category-page-size">每页内容数</Label>
                            <Input id="category-page-size" type="number" min="1" max="200" value={form.list_page_size} onChange={(event) => update("list_page_size", Number(event.target.value))} />
                            <p className="text-xs text-muted-foreground">栏目列表页按这个数量生成分页。</p>
                          </div>
                        ) : null}
                        <div className="space-y-2">
                          <Label htmlFor="category-list-path">
                            {form.page_type === "cover" ? "封面 URL 目录" : "栏目 URL 目录"}
                          </Label>
                          <Input
                            id="category-list-path"
                            value={form.list_path}
                            onChange={(event) => update("list_path", event.target.value)}
                            placeholder={form.page_type === "cover" ? "可留空，表示站点根目录" : "category"}
                            required={form.page_type === "list"}
                          />
                          <p className="text-xs text-muted-foreground">
                            {form.page_type === "cover" ? "封面式栏目允许留空，页面会直接生成在站点根目录。" : "列表页存放的目录路径，如 category。"}
                          </p>
                        </div>
                        <div className="space-y-2">
                          <Label htmlFor="category-list-file-pattern">
                            {form.page_type === "cover" ? "封面文件名规则" : "列表文件名规则"}
                          </Label>
                          <Input
                            id="category-list-file-pattern"
                            value={form.list_file_pattern}
                            onChange={(event) => update("list_file_pattern", event.target.value)}
                            placeholder={form.page_type === "cover" ? "index.html 或 {id}.html" : "{id}.html"}
                            required
                          />
                          <p className="text-xs text-muted-foreground">
                            {form.page_type === "cover"
                              ? "封面式可填写固定文件名（如 index.html）或包含 {id}。"
                              : "列表式必须包含 {id}，分页会自动追加页码。"}
                          </p>
                        </div>
                        {form.page_type === "list" ? (
                          <div key="field-list-template" className="space-y-2">
                            <Label>列表模板</Label>
                            <Select
                              key="select-list-template"
                              value={form.list_template}
                              onValueChange={(value) => update("list_template", value ?? "")}
                              disabled={templatesLoading}
                            >
                              <SelectTrigger className="w-full">
                                <SelectValue placeholder="选择列表模板">
                                  {(val) => val || "选择列表模板"}
                                </SelectValue>
                              </SelectTrigger>
                              <SelectContent>
                                {templateOptions(form.list_template, "list").map((file) => (
                                  <SelectItem key={file.path} value={file.path}>
                                    {file.path}
                                  </SelectItem>
                                ))}
                              </SelectContent>
                            </Select>
                            <p className="text-xs text-muted-foreground">此栏目生成列表页时使用的 HTML 模板。</p>
                          </div>
                        ) : (
                          <div key="field-cover-template" className="space-y-2">
                            <Label>封面模板</Label>
                            <Select
                              key="select-cover-template"
                              value={form.cover_template}
                              onValueChange={(value) => update("cover_template", value ?? "")}
                              disabled={templatesLoading}
                            >
                              <SelectTrigger className="w-full">
                                <SelectValue placeholder="选择封面模板">
                                  {(val) => val || "选择封面模板"}
                                </SelectValue>
                              </SelectTrigger>
                              <SelectContent>
                                {templateOptions(form.cover_template, "cover").map((file) => (
                                  <SelectItem key={file.path} value={file.path}>
                                    {file.path}
                                  </SelectItem>
                                ))}
                              </SelectContent>
                            </Select>
                            <p className="text-xs text-muted-foreground">此栏目生成封面页时使用的 HTML 模板。</p>
                          </div>
                        )}
                        <div className="space-y-2">
                          <Label htmlFor="category-detail-path">内容详情目录</Label>
                          <Input id="category-detail-path" value={form.detail_path} onChange={(event) => update("detail_path", event.target.value)} placeholder="content" required />
                          <p className="text-xs text-muted-foreground">详情页按内容所属栏目解析目录。</p>
                        </div>
                        <div className="space-y-2">
                          <Label htmlFor="category-detail-file-pattern">详情文件名规则</Label>
                          <Input id="category-detail-file-pattern" value={form.detail_file_pattern} onChange={(event) => update("detail_file_pattern", event.target.value)} placeholder="{id}.html" required />
                          <p className="text-xs text-muted-foreground">内容未填写自定义文件名时使用此规则。{"{id}"} 代表内容编号。</p>
                        </div>
                        <div className="space-y-2 sm:col-span-2">
                          <Label>详情模板</Label>
                          <Select value={form.detail_template} onValueChange={(value) => update("detail_template", value ?? "")} disabled={templatesLoading}>
                            <SelectTrigger className="w-full">
                              <SelectValue placeholder="选择详情模板">
                                {(val) => val || "选择详情模板"}
                              </SelectValue>
                            </SelectTrigger>
                            <SelectContent>
                              {templateOptions(form.detail_template, "content").map((file) => <SelectItem key={file.path} value={file.path}>{file.path}</SelectItem>)}
                            </SelectContent>
                          </Select>
                          <p className="text-xs text-muted-foreground">此栏目下内容详情页使用的 HTML 模板。</p>
                        </div>
                      </>
                    )}
                    </div>
                  </ScrollArea>
                </TabsContent>

                {enabledLanguages.map((lang) => {
                  const isDefault = lang.code === defaultLang
                  const fallbackLangName = enabledLanguages.find((l) => l.code === fallbackLang)?.name || fallbackLang
                  const emptyFieldNote = lang.code === fallbackLang
                    ? "留空则保持为空"
                    : `留空将使用兜底语言（${fallbackLangName}）的内容，兜底内容也为空时保持为空`
                  const trans = translations[lang.code] || { name: "", seo_title: "", description: "", cover_content: "" }
                  return (
                    <TabsContent key={lang.id} value={lang.code} className="flex min-h-0 flex-1 flex-col mt-0">
                      <ScrollArea className="min-h-0 w-full flex-1 lg:h-0">
                        <div className="space-y-4 px-4 py-5">
                          <div className={cn(
                            "rounded-md px-4 py-2.5 text-xs flex items-center gap-2 border",
                            isDefault
                              ? "bg-blue-500/10 text-blue-900 dark:text-blue-200 border-blue-500/20"
                              : "bg-amber-500/10 text-amber-900 dark:text-amber-200 border-amber-500/20"
                          )}>
                            <Languages className={cn("size-4 shrink-0", isDefault ? "text-blue-600 dark:text-blue-400" : "text-amber-600 dark:text-amber-400")} />
                            {isDefault ? (
                              <span>这是默认主站语言（<strong>{lang.name}</strong>），栏目名称为必填项。{emptyFieldNote}。</span>
                            ) : (
                              <span>当前正在编辑 <strong>{lang.name}</strong> 语言的栏目翻译。{emptyFieldNote}。</span>
                            )}
                          </div>

                          <div className="space-y-2">
                            <Label htmlFor={`category-name-${lang.code}`}>
                              分类名称
                              {isDefault && <span className="text-destructive"> *</span>}
                            </Label>
                            <Input
                              id={`category-name-${lang.code}`}
                              value={trans.name || ""}
                              onChange={(event) => {
                                updateTranslation(lang.code, { name: event.target.value })
                                if (isDefault) {
                                  update("name", event.target.value)
                                }
                              }}
                              placeholder={isDefault ? "请输入分类名称" : emptyFieldNote}
                              autoFocus={isDefault}
                              required={isDefault}
                            />
                          </div>

                          {form.page_type === "link" ? (
                            <div className="space-y-2">
                              <Label htmlFor={`category-link-url-${lang.code}`}>跳转链接 (URL)</Label>
                              <Input
                                id={`category-link-url-${lang.code}`}
                                value={trans.link_url || ""}
                                onChange={(event) => {
                                  updateTranslation(lang.code, { link_url: event.target.value })
                                  if (isDefault) {
                                    update("link_url", event.target.value)
                                  }
                                }}
                                placeholder={isDefault ? "例如 / 或 https://... 或 #" : emptyFieldNote}
                              />
                              <p className="text-xs text-muted-foreground">
                                {isDefault ? "当前语言的菜单跳转链接。" : `当前语言对应的跳转链接。${emptyFieldNote}。`}
                              </p>
                            </div>
                          ) : (
                            <>
                              <div className="space-y-2">
                                <Label htmlFor={`category-seo-title-${lang.code}`}>SEO 标题</Label>
                                <Input
                                  id={`category-seo-title-${lang.code}`}
                                  value={trans.seo_title || ""}
                                  onChange={(event) => updateTranslation(lang.code, { seo_title: event.target.value })}
                                  placeholder={isDefault ? "用 | 或逗号分隔关键词" : emptyFieldNote}
                                />
                              </div>

                              <div className="space-y-2">
                                <Label htmlFor={`category-description-${lang.code}`}>SEO 描述</Label>
                                <Textarea
                                  id={`category-description-${lang.code}`}
                                  value={trans.description || ""}
                                  onChange={(event) => updateTranslation(lang.code, { description: event.target.value })}
                                  placeholder={isDefault ? "请输入栏目 SEO 描述" : emptyFieldNote}
                                  className="min-h-20"
                                />
                              </div>

                              {form.page_type === "cover" && (
                                <div className="space-y-2">
                                  <Label htmlFor={`category-cover-content-${lang.code}`}>封面内容 / 介绍</Label>
                                  <Textarea
                                    id={`category-cover-content-${lang.code}`}
                                    value={trans.cover_content || ""}
                                    onChange={(event) => updateTranslation(lang.code, { cover_content: event.target.value })}
                                    placeholder={isDefault ? "请输入封面介绍内容（支持 HTML 或文本）" : emptyFieldNote}
                                    className="min-h-28"
                                  />
                                </div>
                              )}
                            </>
                          )}
                        </div>
                      </ScrollArea>
                    </TabsContent>
                  )
                })}
              </Tabs>

              <div className="flex h-12 shrink-0 flex-wrap items-center justify-end gap-2 border-t bg-muted/50 px-4">
                <Button variant="outline" onClick={closeEditor} disabled={saving}>取消</Button>
                <Button onClick={() => save()} disabled={saving || !(translations[defaultLang]?.name?.trim() || form.name.trim())}>
                  {saving ? <LoaderCircle className="animate-spin" /> : null}
                  仅保存
                </Button>
                <Button onClick={() => save(true)} disabled={saving || !(translations[defaultLang]?.name?.trim() || form.name.trim())}>保存并发布</Button>
              </div>
            </>
            )
          ) : (
            <div className="flex flex-1 flex-col items-center justify-center gap-4 px-4 text-center">
              <FolderTree className="size-8 text-muted-foreground" />
              <div className="space-y-1">
                <p className="font-medium">选择一个栏目开始编辑</p>
                <p className="text-sm text-muted-foreground">也可以直接创建新的顶级栏目。</p>
              </div>
              <Button onClick={() => openNew()}><Plus />新增顶级栏目</Button>
            </div>
          )}
        </section>
      </div>

      <ConfirmDialog
        {...deletingDialog}
        onOpenChange={(open) => {
          if (!open) setDeleting(null)
        }}
        title="删除栏目"
        description={
          deleting
            ? `确定删除“${deleting.name}”吗？栏目必须没有子栏目和内容后才能删除。`
            : "确认删除这个栏目吗？"
        }
        confirmLabel="确认删除并发布"
        pending={deleteSaving}
        onConfirm={confirmDelete}
      />
    </div>
  )
}
