import { adminApiPath } from "@/lib/admin-base"
import { APIError, getErrorMessage } from "@/lib/errors"

export type AdminUser = {
  category_ids: number[] | null
  site_ids?: number[] | null
  site_permissions?: Record<number, string[]>
  id: number
  username: string
  flags: string
  is_super: boolean
  group_id: number
  permissions: string[]
}

export type CurrencyInfo = { code: string; exponent: number }
export type SecurityPolicy = { enabled: boolean; window_seconds: number; threshold: number; ban_scope: "global" | "site"; ban_seconds: number; paths: string[] }
export type SecurityPlatform = { trusted_proxies: string[]; nginx_enabled: boolean; nginx_binary: string; nginx_config: string; server_config: string; run_user: string }
export type SecurityEntry = { id: number; site_id: number; network: string; kind: "allow" | "deny"; reason: string; source: string; created_at: string; expires_at: string; revoked_at: string }
export type SecurityEvent = { id: number; site_id: number; ip: string; host: string; path: string; action: string; reason: string; created_at: string }
export type SecuritySync = { state: "disabled" | "pending" | "applied" | "failed"; digest: string; applied_at: string; error: string }
export type SecurityNginx = { status: SecuritySync; http_config: string; server_config: string; runtime_user: string; init_command: string; setup: { ready: boolean; initialized_at?: string; protocol?: number; message?: string } }
export type SecurityNginxFile = { path: string; content: string; modified_at: string }
export const getSecurityPolicy = () => request<SecurityPolicy>("/api/admin/security/policy")
export const saveSecurityPolicy = (input: SecurityPolicy) => request("/api/admin/security/policy", { method: "PUT", body: JSON.stringify(input) })
export const getSecurityPlatform = () => request<SecurityPlatform>("/api/admin/security/platform")
export const saveSecurityPlatform = (input: SecurityPlatform) => request("/api/admin/security/platform", { method: "PUT", body: JSON.stringify(input) })
export const getSecurityEntries = (scope: string, history: boolean, page: number) =>
  request<{ items: SecurityEntry[]; total: number }>(`/api/admin/security/entries${query({ scope, history: String(history), page, include_sites: scope === "global" ? "true" : undefined })}`)
export function addSecurityEntry(
  scope: string,
  input: Pick<SecurityEntry, "network" | "kind" | "reason" | "expires_at">,
  init: RequestInit = {},
) {
  return request<SecurityEntry>(`/api/admin/security/entries?scope=${scope}`, {
    ...init,
    method: "POST",
    body: JSON.stringify(input),
  })
}
export const revokeSecurityEntry = (id: number, siteId: number) =>
  request(`/api/admin/security/entries/${id}${query({ scope: siteId === 0 ? "global" : "site", site_id: siteId || undefined })}`, { method: "DELETE" })
export const getSecurityEvents = (scope: string, page: number) => request<{ items: SecurityEvent[]; total: number }>(`/api/admin/security/events?scope=${scope}&page=${page}`)
export const getSecurityNginx = () => request<SecurityNginx>("/api/admin/security/nginx")
export const getSecurityNginxFile = () => request<SecurityNginxFile>("/api/admin/security/nginx/config")
export const syncSecurityNginx = () => request<SecuritySync>("/api/admin/security/nginx/sync", { method: "POST", body: "{}" })
export type CurrencyRule = { currency: string; rate: string; enabled: boolean; countries: string[] }
export type PricingSettings = { enabled: boolean; base_currency: string; currencies: CurrencyRule[]; max_age_hours: number; rates_updated_at: string; revision: number; country_header: string; trusted_proxies: string[]; refresh_rates?: boolean }
export const getCommercePricing = () => request<{ settings: PricingSettings; supported: CurrencyInfo[] }>("/api/admin/payments/pricing")
export const saveCommercePricing = (input: PricingSettings) => request<PricingSettings>("/api/admin/payments/pricing", { method: "PUT", body: JSON.stringify(input) })
export const getCommerceCurrencyInfo = () => request<{ base_currency: string }>("/api/admin/payments/pricing-options")

export type PaymentAccount = {
  id: number; public_id: string; name: string; provider: string; environment: string
  client_id: string; merchant_id: string; currency: string; public_url: string; return_path: string; enabled: boolean
}
export type PaymentAccountInput = Omit<PaymentAccount, "id" | "public_id"> & { secret: string }
export type CommerceSpecification = { name: string; value: string; unit?: string }
export type CommerceVariant = { fixed_prices?: Record<string, number>; id: number; sku: string; specifications: CommerceSpecification[]; amount: number; enabled: boolean }
export type CommerceDimension = { key: string; name: string; type: "text" | "number" | "select"; unit: string; options: string[] }
export type CommerceDimensionRecord = CommerceDimension & { version: number; product_count: number }
export const getCommerceDimensions = () => request<{ items: CommerceDimensionRecord[] }>("/api/admin/payments/dimensions")
export const saveCommerceDimension = (input: CommerceDimensionRecord) => request<CommerceDimensionRecord>(`/api/admin/payments/dimensions${input.key ? `/${encodeURIComponent(input.key)}` : ""}`, { method: input.key ? "PUT" : "POST", body: JSON.stringify(input) })
export const deleteCommerceDimension = (input: CommerceDimensionRecord) => request(`/api/admin/payments/dimensions/${encodeURIComponent(input.key)}?version=${input.version}`, { method: "DELETE" })
export type CommerceProduct = { enabled: boolean; kind: "physical" | "digital" | "service"; currency: string; dimensions: CommerceDimension[]; variants: CommerceVariant[] }
export type CommerceOffer = {
  sku?: string; specifications?: CommerceSpecification[]
  id: number; name: string; kind: "physical" | "digital" | "service"; amount: number
  currency: string; image_url: string; content_id: number | null; enabled: boolean
}
export type PaymentAttempt = {
  id: string; account_id: number; status: string; transaction_id: string; error: string; created_at: string
}
export type PaymentRefund = {
  id: string; attempt_id: string; amount: number; currency: string; status: string; refund_id: string; error: string
}
export type CommerceOrderLine = CommerceOffer & { quantity: number; line_number: number; shipped_quantity: number }
export type CommerceOrder = {
 source: "checkout" | "admin"; payment_account_id: number
 revision: number; shipments: Shipment[]; events?: OrderEvent[]
  items: CommerceOrderLine[]; item_count?: number
  id: string; buyer_id: number; amount: number; currency: string; status: string; fulfillment_status: string
  email: string; customer_name: string; created_at: string; paid_attempt: string; item: CommerceOffer; quantity: number
  address: { phone: string; street: string; postcode: string; city: string; state: string; country: string }
  attempts?: PaymentAttempt[]; refunds?: PaymentRefund[]
}
export type PaymentEvent = { id: string; reference: string; kind: string; status: string; created_at: string }
export type PaymentStatus = { key_configured: boolean; key_source: "none" | "environment" | "file"; key_can_initialize: boolean; key_requires_restore: boolean; key_can_export: boolean; key_can_adopt: boolean; api_version: string }
export const getPaymentStatus = () => request<PaymentStatus>("/api/admin/payments/status")
export const initializePaymentKey = (input: { mode: "generate" | "import"; key?: string }) => request<{ ok: boolean }>("/api/admin/payments/key", { method: "POST", body: JSON.stringify(input) })
export const adoptPaymentKey = () => request<{ ok: boolean }>("/api/admin/payments/key/adopt", { method: "POST", body: "{}" })
export const installPaymentTemplate = () => request<{ template: string }>("/api/admin/payments/checkout-template", { method: "POST", body: "{}" })
export async function exportPaymentKey() {
  const response = await fetch(endpoint("/api/admin/payments/key/export"), {
    method: "POST", credentials: "include", cache: "no-store",
    headers: { "X-Site-Id": String(getActiveSiteId()), "Content-Type": "application/json" }, body: "{}",
  })
  if (!response.ok) {
    const payload: unknown = await response.json().catch(() => null)
    throw new Error(getErrorMessage(payload, "密钥备份下载失败"))
  }
  return response.blob()
}
export const getPaymentAccounts = () => request<{ items: PaymentAccount[] }>("/api/admin/payments/accounts")
export const createPaymentAccount = (input: PaymentAccountInput) => request<PaymentAccount>("/api/admin/payments/accounts", { method: "POST", body: JSON.stringify(input) })
export const updatePaymentAccount = (input: PaymentAccount) => request(`/api/admin/payments/accounts/${input.id}`, { method: "PUT", body: JSON.stringify({ name: input.name, enabled: input.enabled }) })
export const getCommerceOrders = (page = 1) => request<{ items: CommerceOrder[] }>(`/api/admin/payments/orders?page=${page}`)
export const getCommerceOrder = (id: string) => request<CommerceOrder>(`/api/admin/payments/orders/${id}`)
export const getPaymentEvents = (page = 1) => request<{ items: PaymentEvent[] }>(`/api/admin/payments/events?page=${page}`)
export const syncPayment = (id: string) => request(`/api/admin/payments/attempts/${id}/sync`, { method: "POST", body: "{}" })
export const refundPayment = (id: string) => request(`/api/admin/payments/attempts/${id}/refund`, { method: "POST", body: "{}" })
export const syncPaymentRefund = (id: string) => request(`/api/admin/payments/refunds/${id}/sync`, { method: "POST", body: "{}" })
export const fulfillCommerceOrder = (id: string, status: string) => request(`/api/admin/payments/orders/${id}/fulfillment`, { method: "PUT", body: JSON.stringify({ status }) })

export type Site = {
  id: number
  name: string
  code: string
  domain: string
  public_origin?: string
  aliases: string[]
  redirect_aliases?: boolean
  theme_id: string
  output_dir: string
  is_default: boolean
  status: "active" | "disabled"
  created_at: string
  updated_at: string
}

export type SiteOption = Pick<Site, "id" | "name" | "domain" | "public_origin" | "is_default" | "status">

export const getSiteOptions = () => request<SiteOption[]>("/api/admin/site-options")
export const getSites = () => request<Site[]>("/api/admin/sites")
export const getSite = (id: number) => request<Site>(`/api/admin/sites/${id}`)
export const saveSite = (input: Partial<Site> & { id?: number }) =>
  request<Site>(input.id ? `/api/admin/sites/${input.id}` : "/api/admin/sites", {
    method: input.id ? "PUT" : "POST",
    body: JSON.stringify(input),
  })
export const deleteSite = (id: number) => request(`/api/admin/sites/${id}`, { method: "DELETE" })

export type RedirectRule = {
  id: number
  match_type: "exact" | "regex"
  source_path: string
  target_url: string
  status_code: 301 | 302
  enabled: boolean
  preserve_query: boolean
  note: string
}
export const getRedirects = (params?: { page?: number; page_size?: number; q?: string; export?: boolean }) =>
  request<{ items: RedirectRule[]; total: number; page: number; page_size: number; site_id: number }>(
    `/api/admin/redirects${query({
      page: params?.page,
      page_size: params?.page_size,
      q: params?.q,
      export: params?.export ? 1 : undefined,
    })}`,
  )
export const saveRedirect = (input: RedirectRule) => request(input.id ? `/api/admin/redirects/${input.id}` : "/api/admin/redirects", { method: input.id ? "PUT" : "POST", body: JSON.stringify(input) })
export const deleteRedirect = (id: number) => request(`/api/admin/redirects/${id}`, { method: "DELETE" })
export const importRedirects = (items: unknown[]) => request<{ imported: number }>("/api/admin/redirects/import", { method: "POST", body: JSON.stringify({ items }) })

export const getSiteSettings = (siteId?: number) =>
  request<Record<string, string>>(`/api/admin/site-settings${siteId ? `?site_id=${siteId}` : ""}`)
export const saveSiteSettings = (settings: Record<string, string>, siteId?: number) =>
  request(`/api/admin/site-settings${siteId ? `?site_id=${siteId}` : ""}`, {
    method: "PUT",
    body: JSON.stringify(settings),
  })

export type OperationLog = { id: number; site_id?: number; username: string; method: string; path: string; status: number; ip: string; created_at: string }
export const getOperationLogs = (page: number, username: string) => request<{ items: OperationLog[]; total: number; page_size: number }>(`/api/admin/logs?page=${page}&username=${encodeURIComponent(username)}`)
export type LoginLog = { id: number; username: string; success: boolean; ip: string; created_at: string }
export const getLoginLogs = () => request<{ items: LoginLog[] }>("/api/admin/logins")
export const clearLogs = (before: string) => request<{ ok: boolean }>("/api/admin/logs/clear", { method: "POST", body: JSON.stringify({ before }) })

export type AdminAccount = {
  category_ids?: number[] | null
  site_ids?: number[] | null
  id: number
  username: string
  group_id: number
  is_super: boolean
  disabled: boolean
  password?: string
}
export type AdminGroup = {
  id: number
  name: string
  permissions: string[]
  site_ids?: number[] | null
  site_permissions?: Record<number, string[]>
}
export const getAdminAccounts = () => request<AdminAccount[]>("/api/admin/users")
export const getAdminGroups = () => request<{ items: AdminGroup[]; permissions: { key: string; label: string }[] }>("/api/admin/groups")
export const saveAdminAccount = (input: AdminAccount) => request("/api/admin/users", { method: input.id ? "PUT" : "POST", body: JSON.stringify(input) })
export const deleteAdminAccount = (id: number) => request("/api/admin/users", { method: "DELETE", body: JSON.stringify({ id }) })
export const saveAdminGroup = (input: AdminGroup) => request("/api/admin/groups", { method: input.id ? "PUT" : "POST", body: JSON.stringify(input) })
export const deleteAdminGroup = (id: number) => request("/api/admin/groups", { method: "DELETE", body: JSON.stringify({ id }) })

export type AdminStats = {
  contents: number
  visible_contents: number
  messages: number
  pending_messages: number
  access: AccessLogSummary
}

export type AccessLogMetrics = {
  today_visits: number
  today_errors: number
  recent_visits: number
  recent_errors: number
  recent_users: number
  recent_new_users: number
  recent_pc_users: number
  recent_mobile_users: number
  total_errors: number
  total_404_errors: number
  recent_404_errors: number
  internal_404_errors: number
  internal_404_paths: number
  total_pages: number
  total_requests: number
  retention_days: number
  day_key: string
}

export type AccessLogPageStat = {
  path: string
  visits: number
  unique_ips: number
  // RFC3339 UTC instant; render with the shared TimeText component.
  last_visited_at: string
}

export type AccessLogErrorStat = {
  host: string
  path: string
  status: number
  hits: number
  unique_ips: number
  internal_hits: number
  last_ip: string
  last_ip_blocked: boolean
  // RFC3339 UTC instant; render with the shared TimeText component.
  last_visited_at: string
  last_country_code?: string
  last_region?: string
  last_city?: string
  last_referer: string
  last_referer_kind: string
}

export type AccessLogGeoMode = "visitors" | "all" | "errors" | "bots"

export type AccessLogGeoCityStat = {
  region: string
  city: string
  visits: number
  visitors: number
}

export type AccessLogGeoCountryStat = {
  country_code: string
  visits: number
  visitors: number
  top_cities: AccessLogGeoCityStat[]
}

export type AccessLogGeoSummary = {
  site_id: number
  mode: AccessLogGeoMode
  total_visits: number
  total_visitors: number
  located_visits: number
  located_visitors: number
  unknown_visits: number
  unknown_visitors: number
  countries: AccessLogGeoCountryStat[]
}

export type AccessLogStatusStat = { status: number; hits: number }

export type AccessLogSummary = {
  metrics: AccessLogMetrics
  top_pages: AccessLogPageStat[]
  top_errors: AccessLogErrorStat[]
  status_breakdown: AccessLogStatusStat[]
}

export type AccessLogItem = {
  id: number
  site_id: number
  host: string
  day_key: string
  path: string
  query: string
  method: string
  status: number
  kind: string
  content_type: string
  ip: string
  country_code: string
  region: string
  city: string
  referer: string
  referer_host: string
  referer_kind: string
  user_agent: string
  agent_kind: string
  agent_label: string
  device_kind: string
  // RFC3339 UTC instant; render with the shared TimeText component.
  visited_at: string
}

export type AccessLogFilters = {
  kind?: string
  status?: number
  status_mode?: string
  agent_kind?: string
  device_kind?: string
  referer_kind?: string
  country_code?: string
  window?: string
  path?: string
  path_prefix?: string
  ip?: string
  q?: string
  limit?: number
  offset?: number
  sort?: string
  page?: number
  page_size?: number
}

export type DashboardWindow = "24h" | "today" | "yesterday"

export function getAccessLogs(filters: AccessLogFilters) {
  return request<{ items: AccessLogItem[]; total: number; page: number; page_size: number; site_id: number }>(
    `/api/admin/access-logs${query({ ...filters })}`,
  )
}

export function getAccessLogErrors(filters: AccessLogFilters, init: RequestInit = {}) {
  return request<{ items: AccessLogErrorStat[]; total: number; offset: number; limit: number; site_id: number }>(
    `/api/admin/access-logs/errors${query({ ...filters })}`,
    init,
  )
}

export function getAccessLogPages(filters: Pick<AccessLogFilters, "limit" | "offset" | "window">, init: RequestInit = {}) {
  return request<{ items: AccessLogPageStat[]; total: number; offset: number; limit: number; site_id: number }>(
    `/api/admin/access-logs/pages${query({ ...filters })}`,
    init,
  )
}

export function getAccessLogGeo(
  filters: { window?: string; mode?: AccessLogGeoMode },
  init: RequestInit = {},
) {
  return request<AccessLogGeoSummary>(
    `/api/admin/access-logs/geo${query({ ...filters })}`,
    init,
  )
}

export type AccessLogClearStatus = {
  state: "running" | "completed" | "failed"
  deleted: number
}

export function clearAccessLogs(filters: AccessLogFilters, siteId: number) {
  return request<AccessLogClearStatus>(`/api/admin/access-logs/clear${query({ ...filters })}`, {
    method: "POST",
    headers: { "X-Site-Id": String(siteId) },
  })
}

export function getAccessLogClearStatus(siteId: number, signal: AbortSignal) {
  return request<AccessLogClearStatus | null>("/api/admin/access-logs/clear", {
    headers: { "X-Site-Id": String(siteId) },
    signal,
  })
}

export type ContentTranslationItem = {
  title?: string
  summary?: string
  content?: string
  seo_title?: string
  description?: string
  extra_data?: Record<string, any>
  publish_status?: string
}

export type Content = {
  commerce?: CommerceProduct
  id: number
  route_key: string
  title: string
  code: string
  category_id: number
  summary: string
  content: string
  cover_image: string
  published_at: string
  source: string
  seo_title: string
  description: string
  order_id: number
  featured: number
  visible: number
  model_id?: number
  extra_data?: Record<string, any>
  /** Language the API rendered this item in. */
  lang?: string
  is_fallback?: boolean
  fallback_lang?: string
  translations?: Record<string, ContentTranslationItem>
}

export type ContentListItem = Pick<Content,
  "id" | "title" | "code" | "category_id" | "cover_image" | "published_at" | "featured" | "visible"
> & { updated_at: string; url?: string }

export type ContentInput = Omit<Content, "id" | "route_key"> & {
  route_key?: string
  translations?: Record<string, ContentTranslationItem>
}

export type MediaStorageSettings = {
  enabled: boolean
  images: boolean
  endpoint: string
  bucket: string
  public_url: string
  access_key: string
  has_secret: boolean
}

export const getMediaStorage = () =>
  request<MediaStorageSettings>("/api/admin/media-storage")

export const saveMediaStorage = (input: MediaStorageSettings & { secret: string }) =>
  request<MediaStorageSettings>("/api/admin/media-storage", {
    method: "PUT",
    body: JSON.stringify(input),
  })

export const testMediaStorage = (input: MediaStorageSettings & { secret: string }) =>
  request<{ ok: boolean }>("/api/admin/media-storage/test", {
    method: "POST",
    body: JSON.stringify(input),
  })

export type MediaMigrationPreview = { count: number; bytes: number; through_id: number; ready: boolean }
export type MediaMigrationFailure = { id: number; name: string; error: string }
export type MediaMigrationBatch = {
  migrated: number
  failures: MediaMigrationFailure[]
  after_id: number
  more: boolean
}

export const getMediaMigration = (siteId: number) =>
  request<MediaMigrationPreview>(`/api/admin/media-storage/migrate?site_id=${siteId}`)

export const migrateMediaBatch = (siteId: number, afterId: number, throughId: number) =>
  request<MediaMigrationBatch>(`/api/admin/media-storage/migrate?site_id=${siteId}`, {
    method: "POST",
    body: JSON.stringify({ after_id: afterId, through_id: throughId }),
  })

export type MediaCleanupBatch = Omit<MediaMigrationBatch, "migrated"> & { removed: number; bytes: number }

export const getMediaCleanup = (siteId: number) =>
  request<MediaMigrationPreview>(`/api/admin/media-storage/cleanup?site_id=${siteId}`)

export const cleanMediaBatch = (siteId: number, afterId: number, throughId: number) =>
  request<MediaCleanupBatch>(`/api/admin/media-storage/cleanup?site_id=${siteId}`, {
    method: "POST",
    body: JSON.stringify({ after_id: afterId, through_id: throughId }),
  })

export type MediaKind = "image" | "pdf"

export type MediaAsset = {
  id: number
  kind: MediaKind
  storage: "local" | "r2"
  language?: string
  url: string
  original_name: string
  mime_type: string
  size_bytes: number
  width: number
  height: number
  sha256: string
  status: string
  uploaded_by: string
  created_at: string
}

export type MediaPage = {
  page: number
  page_size: number
  total: number
  items: MediaAsset[]
}

export type ContentPage = {
  query: string
  page: number
  page_size: number
  total: number
  items: ContentListItem[]
}

export type MessageItem = {
  id: number
  class_id?: number
  class_name?: string
  title: string
  name: string
  phone: string
  mobile: string
  email: string
  address: string
  content: string
  created_at: string
  state: number
  content_id: number
  ip?: string
  extra_data?: Record<string, any>
  notification_status?: "pending" | "sent" | "failed" | "disabled"
  notification_error?: string
  notified_at?: string
}

// Feishu (Lark) custom-bot notification settings for the current site.
export type MessageWebhookSettings = {
  enabled: boolean
  webhook_url: string
}

export type MessagePage = {
  page: number
  page_size: number
  total: number
  items: MessageItem[]
}

export type FeedbackItem = MessageItem
export type FeedbackPage = MessagePage

export type ModelTable = {
  id: number
  table_name: string
  name: string
  description: string
  is_default: number
  created_at: string
  field_count?: number
}

export type ModelField = {
  id: number
  table_id: number
  field_name: string
  field_label: string
  field_type: string
  field_options: string
  description: string
  sort_order: number
  is_system: number
  is_translatable?: number
}

export type Language = {
  id: number
  code: string
  name: string
  /** Primary site language: generated at the site root and used as the base language. */
  is_default: number
  is_fallback: number
  is_enabled: number
  sort_order: number
  path_prefix: string
  site_mode?: string
  domain?: string
  public_origin?: string
  output_dir?: string
  /** Language the admin backend shows by default in category and content lists. */
  is_admin_default: number
  contact_card_ids?: string[]
}

export type LanguageInput = Omit<Language, "id" | "public_origin">

export type ContactChannel = {
  label: string
  url: string
  qr_url: string
}

export type ContactCard = {
  id: string
  name: string
  email: string
  phone: string
  address: string
  channels: ContactChannel[] | null
}

export type ContactCardLibrary = {
  cards: ContactCard[]
  revision: string
}

export type SystemModel = {
  id: number
  name: string
  table_id: number
  table_name?: string
  description: string
  entry_fields: { field: string; label: string; cover_source_sites?: string }[]
  must_fields: string[]
  is_default: number
  sort_order: number
  created_at: string
}

export type FeedbackClass = {
  id: number
  name: string
  description: string
  fields_config: { field: string; label: string }[]
  must_fields: string[]
  sort_order: number
  created_at: string
  item_count?: number
}

export type FeedbackField = {
  id: number
  field_name: string
  field_label: string
  field_type: string
  field_options: string
  description: string
  sort_order: number
  is_system: number
}

export type CategoryTranslationItem = {
  name?: string
  seo_title?: string
  description?: string
  cover_content?: string
  link_url?: string
}

export type CategoryItem = {
  commerce_enabled?: boolean
  id: number
  name: string
  parent_id: number
  order_id: number
  list_page_size: number
  page_type: "list" | "cover" | "link"
  route_id: number
  content_count: number
  list_path: string
  list_file_pattern: string
  list_template: string
  cover_template: string
  detail_path: string
  detail_file_pattern: string
  detail_template: string
  seo_title?: string
  description?: string
  cover_content?: string
  model_id?: number
  link_url?: string
  nav_position?: string
  /** Language the API rendered this category in. */
  lang?: string
  is_fallback?: boolean
  fallback_lang?: string
  translations?: Record<string, CategoryTranslationItem>
}

export type CategoryOption = Pick<
  CategoryItem,
  "id" | "name" | "parent_id" | "order_id" | "page_type" | "model_id" | "commerce_enabled"
>

export type CategoryInput = Omit<CategoryItem, "id" | "route_id" | "content_count"> & {
  route_id?: number
  translations?: Record<string, CategoryTranslationItem>
}

export type ThemeFileKind = "css" | "js" | "image" | "template"
export type CustomFileKind = Exclude<ThemeFileKind, "template">

export type ThemeFile = {
  path: string
  size: number
  modified_at: string
}

export type ThemeFiles = {
  name: string
  active_theme: string
  themes: ThemeInfo[]
  template_groups_catalog: ThemeInfo[]
  css_files: ThemeFile[]
  js_files: ThemeFile[]
  image_files: ThemeFile[]
  custom_files: {
    css: ThemeFile[]
    js: ThemeFile[]
    images: ThemeFile[]
  }
  template_files: ThemeFile[]
  template_groups: ThemeTemplateGroup[]
}

export type ThemeInfo = {
  id: string
  name: string
  version?: string
  description?: string
  author?: string
  active: boolean
}

export type ThemeTemplateGroup = {
  key: string
  label: string
  count: number
  files: ThemeFile[]
  assignments: ThemeTemplateAssignment[]
}

export type ThemeTemplateAssignment = {
  key: string
  label: string
  dimension: string
  dimension_name: string
  template_path: string
  available: boolean
}

export type ThemeFileContent = ThemeFile & {
  kind: ThemeFileKind
  content: string
}

export type TemplateLabelContext = "any" | "home" | "category" | "list" | "detail"

export type TemplateLabelCategory = {
  id: number
  name: string
  sort_order: number
  label_count: number
}

export type TemplateLabel = {
  id: number
  key: string
  name: string
  category_id: number
  category_name: string
  context: TemplateLabelContext
  description: string
  content: string
  temptext?: string
  listvar?: string
  rownum?: number
  subnews?: number
  showdate?: string
  sort_order: number
  created_at: string
  updated_at: string
}

export type TemplateLabelInput = {
  key: string
  name: string
  category_id: number
  context: TemplateLabelContext
  description: string
  content: string
  temptext?: string
  listvar?: string
  rownum?: number
  subnews?: number
  showdate?: string
  sort_order: number
}

export type TemplateField = {
  name: string
  type: string
  description: string
}

export type TemplateTag = {
  name: string
  category: string
  signature: string
  description: string
  context: string
  example: string
  fields?: TemplateField[]
}

export type TemplateLabelsResponse = {
  page: number
  page_size: number
  total: number
  items: TemplateLabel[]
  categories?: TemplateLabelCategory[]
  template_tags?: TemplateTag[]
}

export type UpdateCheck = {
  current_version: string
  latest_version: string
  latest_tag: string
  update_available: boolean
  can_update: boolean
  release_available: boolean
  asset_name: string
  release_url: string
  release_notes: string
}

type SessionResponse = { user: AdminUser }

const apiBase = (import.meta.env.VITE_API_BASE ?? "").replace(/\/$/, "")

function endpoint(path: string) {
  return `${apiBase}${adminApiPath(path)}`
}

let currentActiveSiteId: number = 1

export function setActiveSiteId(id: number) {
  currentActiveSiteId = id
  try {
    localStorage.setItem("gocms_active_site_id", String(id))
    if (import.meta.env.DEV) document.cookie = `gocms_dev_site_id=${id}; Path=/; SameSite=Lax`
  } catch {}
}

export function getActiveSiteId(): number {
  try {
    const saved = localStorage.getItem("gocms_active_site_id")
    if (saved) {
      const parsed = parseInt(saved, 10)
      if (parsed > 0) return parsed
    }
  } catch {}
  return currentActiveSiteId || 1
}

async function request<T>(path: string, init: RequestInit = {}) {
  const headers = new Headers(init.headers)
  if (!headers.has("Accept")) headers.set("Accept", "application/json")
  if (!headers.has("X-Site-Id")) {
    headers.set("X-Site-Id", String(getActiveSiteId()))
  }
  if (init.body && !(init.body instanceof FormData) && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json")
  }
  const response = await fetch(endpoint(path), {
    ...init,
    credentials: "include",
    cache: "no-store",
    headers,
  })
  const contentType = response.headers.get("content-type") ?? ""
  const payload = contentType.includes("application/json") || contentType.includes("+json")
    ? await response.json()
    : await response.text()
  if (!response.ok) {
    const fallback = [502, 503, 504].includes(response.status)
      ? `服务器或代理暂时无法处理请求（HTTP ${response.status}），请稍后重试`
      : `请求失败（${response.status}）`
    throw new APIError(response.status, getErrorMessage(payload, fallback))
  }
  return payload as T
}

function query(params: Record<string, string | number | undefined>) {
  const search = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== "") {
      search.set(key, String(value))
    }
  })
  const encoded = search.toString()
  return encoded ? `?${encoded}` : ""
}

export type AdminSettingsResponse = { admin_name: string; admin_path: string }
export const getAdminSettings = () => request<AdminSettingsResponse>("/api/admin/settings")
export const updateAdminName = (name: string) =>
  request<AdminSettingsResponse>("/api/admin/settings", { method: "PUT", body: JSON.stringify({ admin_name: name }) })
export const updateAdminPath = (path: string) =>
  request<AdminSettingsResponse>("/api/admin/settings", { method: "PUT", body: JSON.stringify({ admin_path: path }) })

export async function getSession() {
  const response = await request<SessionResponse>("/api/admin/session")
  if (!response?.user || typeof response.user.username !== "string" || !Array.isArray(response.user.permissions)) {
    throw new Error("登录状态响应无效，请稍后重试")
  }
  return response
}

export function getSetupStatus() {
  return request<{ needs_setup: boolean }>("/api/admin/setup-status")
}

export function login(username: string, password: string) {
  return request<SessionResponse>("/api/admin/login", {
    method: "POST",
    body: JSON.stringify({ username, password }),
  })
}

export function logout() {
  return request<{ ok: boolean }>("/api/admin/logout", { method: "POST" })
}

export function getStats(options: { includeTop?: boolean; window?: DashboardWindow; refresh?: boolean } = {}, init: RequestInit = {}) {
  return request<AdminStats>(`/api/admin/stats${query({ include_top: options.includeTop === false ? "false" : undefined, window: options.window, refresh: options.refresh ? "true" : undefined })}`, init)
}

export function getContent(page: number, pageSize: number, search: string, categoryID = 0, lang?: string, includeChildren = false, visible?: "0" | "1") {
  return request<ContentPage>(
    `/api/admin/content${query({
      page,
      page_size: pageSize,
      q: search,
      category_id: categoryID || undefined,
      include_children: includeChildren ? 1 : undefined,
      lang: lang || undefined,
      visible,
    })}`,
  )
}

export function getContentItem(id: number, lang?: string) {
  return request<Content>(`/api/admin/content/${id}${query({ lang: lang || undefined })}`)
}

export function contentImagePreviewURL(siteId: number, path: string) {
  return endpoint(`/api/admin/content/image-preview${query({ site_id: siteId, path })}`)
}

export function getCategories(lang?: string) {
  return request<CategoryItem[]>(`/api/admin/categories${query({ lang: lang || undefined })}`)
}

export function getCategoryOptions(lang?: string) {
  return request<CategoryOption[]>(`/api/admin/categories${query({ view: "options", lang: lang || undefined })}`)
}

export function getCategoryItem(id: number, lang?: string) {
  return request<CategoryItem>(`/api/admin/categories/${id}${query({ lang: lang || undefined })}`)
}

export function getLanguages(siteId?: number) {
  return request<Language[]>(`/api/admin/languages${query({ site_id: siteId })}`)
}

export function getContactCards(siteId: number) {
  return request<ContactCardLibrary>(`/api/admin/languages/contact-cards${query({ site_id: siteId })}`)
}

export function saveContactCards(siteId: number, payload: ContactCardLibrary) {
  return request<ContactCardLibrary>(`/api/admin/languages/contact-cards${query({ site_id: siteId })}`, {
    method: "PUT",
    body: JSON.stringify(payload),
  })
}

export function createLanguage(payload: LanguageInput) {
  return request<{ ok: boolean; id: number }>("/api/admin/languages", {
    method: "POST",
    body: JSON.stringify(payload),
  })
}

export function updateLanguage(id: number, payload: LanguageInput) {
  return request<{ ok: boolean }>(`/api/admin/languages/${id}`, {
    method: "PUT",
    body: JSON.stringify(payload),
  })
}

export function deleteLanguage(id: number) {
  return request<{ ok: boolean }>(`/api/admin/languages/${id}`, {
    method: "DELETE",
  })
}

export function createCategory(payload: CategoryInput, publish = false, lang?: string) {
  return request<SaveResponse>(`/api/admin/categories${query({ publish: publish ? 1 : undefined, lang: lang || undefined })}`, {
    method: "POST",
    body: JSON.stringify(payload),
  })
}

export function updateCategory(id: number, payload: CategoryInput, publish = false, lang?: string) {
  return request<SaveResponse>(`/api/admin/categories/${id}${query({ publish: publish ? 1 : undefined, lang: lang || undefined })}`, {
    method: "PUT",
    body: JSON.stringify(payload),
  })
}

export function deleteCategory(id: number, publish = false) {
  return request<SaveResponse>(`/api/admin/categories/${id}${publish ? "?publish=1" : ""}`, {
    method: "DELETE",
  })
}

function contentSaveQuery(publish: boolean, lang?: string) {
  return query({
    publish: publish ? 1 : undefined,
    publish_utc_offset: publish ? -new Date().getTimezoneOffset() : undefined,
    lang: lang || undefined,
  })
}

export function createContent(payload: ContentInput, publish = false, lang?: string) {
  return request<SaveResponse>(`/api/admin/content${contentSaveQuery(publish, lang)}`, {
    method: "POST",
    body: JSON.stringify(payload),
  })
}

export function updateContent(id: number, payload: ContentInput, publish = false, lang?: string) {
  return request<SaveResponse>(`/api/admin/content/${id}${contentSaveQuery(publish, lang)}`, {
    method: "PUT",
    body: JSON.stringify(payload),
  })
}

export function deleteContent(id: number, publish = false) {
  return request<SaveResponse>(`/api/admin/content/${id}${publish ? "?publish=1" : ""}`, {
    method: "DELETE",
  })
}

export function uploadMedia(file: File) {
  const body = new FormData()
  body.append("file", file)
  return request<{ ok: boolean; asset: MediaAsset }>("/api/admin/media", {
    method: "POST",
    body,
  })
}

export function uploadPDF(file: File, language: string) {
  const body = new FormData()
  body.append("file", file)
  return request<{ ok: boolean; asset: MediaAsset; reused?: boolean }>(
    `/api/admin/media${query({ kind: "pdf", language })}`,
    { method: "POST", body },
  )
}

export function getMedia(page = 1, pageSize = 20, search = "", contentID = 0, kind: MediaKind = "image", includeDeleting = false) {
  return request<MediaPage>(
    `/api/admin/media${query({ page, page_size: pageSize, q: search, content_id: contentID || undefined, kind, include_deleting: includeDeleting ? 1 : undefined })}`,
  )
}

export function getMessages(page: number, pageSize: number) {
  return request<MessagePage>(
    `/api/admin/messages${query({ page, page_size: pageSize })}`,
  )
}

export function updateMessageState(id: number, state: number) {
  return request<{ ok: boolean }>(`/api/admin/messages/${id}`, {
    method: "PATCH",
    body: JSON.stringify({ state }),
  })
}

export function deleteMessage(id: number) {
  return request<{ ok: boolean }>(`/api/admin/messages/${id}`, {
    method: "DELETE",
  })
}

export function getMessageWebhook() {
  return request<MessageWebhookSettings>("/api/admin/messages/webhook")
}

export function saveMessageWebhook(data: MessageWebhookSettings) {
  return request<MessageWebhookSettings>("/api/admin/messages/webhook", {
    method: "PUT",
    body: JSON.stringify(data),
  })
}

export function testMessageWebhook(webhookUrl: string) {
  return request<{ ok: boolean }>("/api/admin/messages/webhook/test", {
    method: "POST",
    body: JSON.stringify({ webhook_url: webhookUrl }),
  })
}

// Background failures (a message that could not be pushed to Feishu, for
// example) are filed here so the admin shell can surface them on every page.
export type AdminNotification = {
  id: number
  site_id: number
  kind: string
  level: "info" | "warning" | "error"
  title: string
  detail: string
  link_view: string
  occurrences: number
  created_at: string
  updated_at: string
  read_at: string
}

export type AdminNotificationPage = {
  items: AdminNotification[]
  unread: number
}

export function getAdminNotifications(limit = 50, background = false) {
  return request<AdminNotificationPage>(`/api/admin/notifications${query({ limit })}`, {
    headers: background ? { "X-GoCMS-Background": "1" } : undefined,
  })
}

export function markAdminNotificationsRead(payload: { ids?: number[]; all?: boolean }) {
  return request<{ ok: boolean; unread: number }>("/api/admin/notifications", {
    method: "POST",
    body: JSON.stringify(payload),
  })
}

export type ContentEditorModel = Pick<SystemModel, "id" | "name" | "table_id" | "entry_fields" | "must_fields">
export type CategoryModelOption = Pick<SystemModel, "id" | "name" | "table_id" | "table_name">

export function getContentEditorSchema() {
  return request<{ models: ContentEditorModel[]; fields: ModelField[] }>("/api/admin/content/editor-schema")
}

export function getCategoryEditorOptions() {
  return request<Pick<ThemeFiles, "template_files" | "template_groups"> & {
    models: CategoryModelOption[]
  }>("/api/admin/categories/editor-options")
}

// Model Tables, Fields, Models
export function getModelTables() {
  return request<ModelTable[]>("/api/admin/model-tables")
}

export function saveModelTable(data: Partial<ModelTable>) {
  if (data.id) {
    return request<{ ok: boolean }>(`/api/admin/model-tables/${data.id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    })
  }
  return request<{ ok: boolean; id: number }>("/api/admin/model-tables", {
    method: "POST",
    body: JSON.stringify(data),
  })
}

export function deleteModelTable(id: number) {
  return request<{ ok: boolean }>(`/api/admin/model-tables/${id}`, { method: "DELETE" })
}

export function getModelFields(tableId?: number) {
  return request<ModelField[]>(`/api/admin/model-fields${query({ table_id: tableId || undefined })}`)
}

export function saveModelField(data: Partial<ModelField>) {
  if (data.id) {
    return request<{ ok: boolean }>(`/api/admin/model-fields/${data.id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    })
  }
  return request<{ ok: boolean; id: number }>("/api/admin/model-fields", {
    method: "POST",
    body: JSON.stringify(data),
  })
}

export function deleteModelField(id: number) {
  return request<{ ok: boolean }>(`/api/admin/model-fields/${id}`, { method: "DELETE" })
}

export function getSystemModels() {
  return request<SystemModel[]>("/api/admin/models")
}

export function saveSystemModel(data: Partial<SystemModel>) {
  if (data.id) {
    return request<{ ok: boolean }>(`/api/admin/models/${data.id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    })
  }
  return request<{ ok: boolean; id: number }>("/api/admin/models", {
    method: "POST",
    body: JSON.stringify(data),
  })
}

export function deleteSystemModel(id: number) {
  return request<{ ok: boolean }>(`/api/admin/models/${id}`, { method: "DELETE" })
}

// Custom Feedback
export function getFeedbacks(page: number, pageSize: number, classId?: number, state?: number | string, keyword?: string) {
  return request<FeedbackPage>(
    `/api/admin/feedback${query({
      page,
      page_size: pageSize,
      class_id: classId || undefined,
      state: state !== "" && state !== undefined ? state : undefined,
      keyword: keyword || undefined,
    })}`,
  )
}

export function getFeedbackItem(id: number) {
  return request<FeedbackItem>(`/api/admin/feedback/${id}`)
}

export function updateFeedbackState(id: number, state: number) {
  return request<{ ok: boolean }>(`/api/admin/feedback/${id}`, {
    method: "PATCH",
    body: JSON.stringify({ state }),
  })
}

export function deleteFeedback(id: number) {
  return request<{ ok: boolean }>(`/api/admin/feedback/${id}`, {
    method: "DELETE",
  })
}

export function batchDeleteFeedbacks(ids: number[]) {
  return request<{ ok: boolean }>("/api/admin/feedback/batch-delete", {
    method: "POST",
    body: JSON.stringify({ ids }),
  })
}

export function getFeedbackClasses() {
  return request<FeedbackClass[]>("/api/admin/feedback-classes")
}

export function saveFeedbackClass(data: Partial<FeedbackClass>) {
  if (data.id) {
    return request<{ ok: boolean }>(`/api/admin/feedback-classes/${data.id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    })
  }
  return request<{ ok: boolean; id: number }>("/api/admin/feedback-classes", {
    method: "POST",
    body: JSON.stringify(data),
  })
}

export function deleteFeedbackClass(id: number) {
  return request<{ ok: boolean }>(`/api/admin/feedback-classes/${id}`, { method: "DELETE" })
}

export function getFeedbackFields() {
  return request<FeedbackField[]>("/api/admin/feedback-fields")
}

export function saveFeedbackField(data: Partial<FeedbackField>) {
  if (data.id) {
    return request<{ ok: boolean }>(`/api/admin/feedback-fields/${data.id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    })
  }
  return request<{ ok: boolean; id: number }>("/api/admin/feedback-fields", {
    method: "POST",
    body: JSON.stringify(data),
  })
}

export function deleteFeedbackField(id: number) {
  return request<{ ok: boolean }>(`/api/admin/feedback-fields/${id}`, { method: "DELETE" })
}

export type Publication = {
  state: "idle" | "running" | "success" | "failed"
  started: string
  finished: string
  files: number
  contents: number
  error?: string
  content_id?: number
  queued?: boolean
  progress?: { stage: "preparing" | "rendering" | "assembling" | "writing" | "installing"; completed: number; total?: number }
}
export type SaveResponse = { ok: boolean; publication?: Publication; publish_started?: boolean }
export function getPublication(siteId?: number, background = false, signal?: AbortSignal) {
  return request<Publication>(`/api/admin/publish${query({ site_id: siteId })}`, {
    signal,
    headers: background ? { "X-GoCMS-Background": "1" } : undefined,
  })
}
export function publishContent(id: number) {
  return request<Publication>("/api/admin/publish/content", {
    method: "POST",
    body: JSON.stringify({ id }),
  })
}
export function publishSite(siteId?: number) { return request<Publication>(`/api/admin/publish${query({ site_id: siteId })}`, { method: "POST" }) }
export type SitemapFormat = "html" | "xml"
export type IndexFormat = SitemapFormat | "llms"
export type PublishIndexFile = {
  format: IndexFormat
  path: string
  url: string
  exists: boolean
  updated_at: string | null
  aliases?: Array<{ path: string; url: string; exists: boolean }>
}
export type PublishTarget = {
  id: string
  name: string
  mode: "subdir" | "standalone"
  url: string
  languages: Array<{ code: string; name: string; path: string }>
  files: PublishIndexFile[]
  published: boolean
  issue?: string
}
export function getPublishTargets(siteId: number) {
  return request<{ targets: PublishTarget[] }>(`/api/admin/publish/indexes${query({ site_id: siteId })}`)
}
export function generatePublishIndexes(siteId: number, target: string, format: IndexFormat | "all") {
  return request<{ ok: boolean; targets: PublishTarget[] }>(`/api/admin/publish/indexes${query({ site_id: siteId })}`, {
    method: "POST",
    body: JSON.stringify({ target, format }),
  })
}
export type SitemapResponse = { ok: boolean; format: SitemapFormat; path: string }
export function generateSitemap(format: SitemapFormat) {
  return request<SitemapResponse>("/api/admin/publish/sitemap", {
    method: "POST",
    body: JSON.stringify({ format }),
  })
}

export function getThemeFiles() {
  return request<ThemeFiles>("/api/admin/templates")
}

export function activateTheme(id: string) {
  return request<{ ok: boolean; theme: ThemeInfo; publish_started: boolean; publication?: Publication }>("/api/admin/templates/activate", {
    method: "POST",
    body: JSON.stringify({ id }),
  })
}

export function importTheme(file: File) {
  const body = new FormData()
  body.append("theme", file)
  return request<{ ok: boolean; theme: ThemeInfo }>("/api/admin/templates/import", {
    method: "POST",
    body,
  })
}

export function themeExportURL(id?: string) {
  return endpoint(`/api/admin/templates/export${query({ id, site_id: getActiveSiteId() })}`)
}


export function getThemeFile(kind: ThemeFileKind, filePath: string) {
  const params = new URLSearchParams({ kind, path: filePath })
  return request<ThemeFileContent>(`/api/admin/templates?${params.toString()}`)
}

export function updateThemeFile(kind: ThemeFileKind, filePath: string, content: string) {
  return request<{ ok: boolean; file: ThemeFile }>("/api/admin/templates/files", {
    method: "PUT",
    body: JSON.stringify({ kind, path: filePath, content }),
  })
}

export function uploadThemeFile(kind: CustomFileKind, file: File, filePath?: string) {
  const body = new FormData()
  body.append("kind", kind)
  body.append("file", file)
  if (filePath) body.append("path", filePath)
  return request<{ ok: boolean; file: ThemeFile }>("/api/admin/templates/files", {
    method: "POST",
    body,
  })
}

export function deleteThemeFile(kind: CustomFileKind, filePath: string) {
  return request<{ ok: boolean }>(`/api/admin/templates/files${query({ kind, path: filePath })}`, {
    method: "DELETE",
  })
}

export function updateThemeAssignment(key: string, templatePath: string) {
  return request<{ ok: boolean; key: string; template_path: string }>(`/api/admin/templates/assignments/${encodeURIComponent(key)}`, {
    method: "PUT",
    body: JSON.stringify({ template_path: templatePath }),
  })
}

export function getTemplateLabels(
  page = 1,
  queryText = "",
  categoryID = 0,
  options?: { includeTags?: boolean; includeCategories?: boolean },
) {
  return request<TemplateLabelsResponse>(
    `/api/admin/templates/label-templates${query({
      page,
      page_size: 20,
      q: queryText,
      category_id: categoryID,
      include_tags: options?.includeTags === false ? 0 : undefined,
      include_categories: options?.includeCategories === false ? 0 : undefined,
    })}`,
  )
}

export function getTemplateLabel(id: number) {
  return request<TemplateLabel>(`/api/admin/templates/label-templates/${id}`)
}

export function createTemplateLabel(input: TemplateLabelInput, publish = false) {
  return request<{ ok: boolean; item: TemplateLabel; publication?: Publication; publish_started?: boolean }>(`/api/admin/templates/label-templates${publish ? "?publish=1" : ""}`, {
    method: "POST",
    body: JSON.stringify(input),
  })
}

export function updateTemplateLabel(id: number, input: TemplateLabelInput, publish = false) {
  return request<{ ok: boolean; item: TemplateLabel; publication?: Publication; publish_started?: boolean }>(`/api/admin/templates/label-templates/${id}${publish ? "?publish=1" : ""}`, {
    method: "PUT",
    body: JSON.stringify(input),
  })
}

export function deleteTemplateLabel(id: number, publish = false) {
  return request<{ ok: boolean; publication?: Publication; publish_started?: boolean }>(`/api/admin/templates/label-templates/${id}${publish ? "?publish=1" : ""}`, {
    method: "DELETE",
  })
}

export function createTemplateLabelCategory(name: string, sortOrder = 0) {
  return request<{ ok: boolean; category: TemplateLabelCategory }>("/api/admin/templates/label-categories", {
    method: "POST",
    body: JSON.stringify({ name, sort_order: sortOrder }),
  })
}

export function updateTemplateLabelCategory(id: number, name: string, sortOrder = 0) {
  return request<{ ok: boolean; category: TemplateLabelCategory }>(`/api/admin/templates/label-categories/${id}`, {
    method: "PUT",
    body: JSON.stringify({ name, sort_order: sortOrder }),
  })
}

export function deleteTemplateLabelCategory(id: number) {
  return request<{ ok: boolean }>(`/api/admin/templates/label-categories/${id}`, {
    method: "DELETE",
  })
}

export function checkForUpdate(currentVersion: string) {
  return request<UpdateCheck>(`/api/admin/update/check${query({ current_version: currentVersion })}`)
}

export function installUpdate(currentVersion: string) {
  return request<{ ok: boolean; version: string; message: string }>("/api/admin/update", {
    method: "POST",
    body: JSON.stringify({ current_version: currentVersion }),
  })
}

export type ApiKeyStatus = "active" | "revoked" | "expired"

export type ApiKey = {
  id: number
  admin_id: number
  admin_username: string
  name: string
  key_prefix: string
  expires_at?: string | null
  revoked_at?: string | null
  revoked_by_admin_id?: number | null
  created_by_admin_id?: number | null
  created_by_username?: string
  last_used_at?: string | null
  last_used_ip?: string
  created_at: string
  updated_at: string
  status: ApiKeyStatus
}

export type ApiKeyWithSecret = ApiKey & {
  key: string
}

export type ApiKeyEvent = {
  id: number
  api_key_id: number | null
  actor_admin_id: number | null
  actor_username?: string
  event_type: "created" | "revoked" | "rotated" | string
  client_ip: string
  metadata?: Record<string, any>
  created_at: string
}

export function getApiKeys() {
  return request<{ ok: boolean; success: boolean; data: ApiKey[] }>("/api/admin/api-keys")
}

export function createApiKey(data: { name: string; expires_at?: string | null }) {
  return request<{ ok: boolean; success: boolean; data: ApiKeyWithSecret; message?: string }>("/api/admin/api-keys", {
    method: "POST",
    body: JSON.stringify(data),
  })
}

export function rotateApiKey(id: number) {
  return request<{ ok: boolean; success: boolean; data: ApiKeyWithSecret; message?: string }>(`/api/admin/api-keys/${id}/rotate`, {
    method: "POST",
  })
}

export function revokeApiKey(id: number, reason?: string) {
  return request<{ ok: boolean; success: boolean; data: ApiKey; message?: string }>(`/api/admin/api-keys/${id}/revoke`, {
    method: "POST",
    body: JSON.stringify({ reason }),
  })
}

export function getApiKeyEvents(id: number) {
  return request<{ ok: boolean; success: boolean; data: ApiKeyEvent[] }>(`/api/admin/api-keys/${id}/events`)
}


export function generateLLMS() {
  return request<{ ok: boolean; path: string }>("/api/admin/publish/llms", { method: "POST" })
}

export type MediaReference = {
  url?: string
  content_id: number
  title: string
  field_name: string
}

export type MediaDetail = MediaAsset & { references: MediaReference[] }

export function getMediaItem(id: number) {
  return request<MediaDetail>(`/api/admin/media/${id}`)
}

export function deleteMedia(id: number) {
  return request<{ ok: boolean }>(`/api/admin/media/${id}`, { method: "DELETE" })
}

export type SiteUser = {
  max_sessions: number
  id: number
  username: string
  email?: string
  display_name: string
  status: "active" | "disabled" | "pending"
  created_at: string
  last_login_at?: string
  vip_expires_at?: string
  is_vip?: boolean
}
export const getSiteUsers = (page: number, q: string, siteId?: number) =>
  request<{ items: SiteUser[]; total: number; page_size: number }>(
    `/api/admin/site-users?page=${page}&q=${encodeURIComponent(q)}${siteId ? `&site_id=${siteId}` : ""}`
  )
export const setSiteUserStatus = (id: number, status: SiteUser["status"]) =>
  request("/api/admin/site-users", { method: "PATCH", body: JSON.stringify({ id, status }) })
export const deleteSiteUser = (id: number) =>
  request("/api/admin/site-users", { method: "DELETE", body: JSON.stringify({ id }) })
export type MemberGroup = { id: number; name: string; slug: string; description: string; sort_order: number; status: "active" | "disabled"; is_default?: boolean }
export type MemberGroupMember = { id: number; username: string; email: string; display_name: string; status: string; expires_at?: string }
export const getMemberGroups = (siteId?: number) =>
  request<{ items: MemberGroup[] }>(`/api/admin/member-groups${siteId ? `?site_id=${siteId}` : ""}`)
export const saveMemberGroup = (input: Partial<MemberGroup> & { id?: number }) =>
  request("/api/admin/member-groups", { method: input.id ? "PATCH" : "POST", body: JSON.stringify(input) })
export const deleteMemberGroup = (id: number) =>
  request("/api/admin/member-groups", { method: "DELETE", body: JSON.stringify({ id }) })
export const getMemberGroupMembers = (id: number, siteId?: number, page = 1, pageSize = 30) =>
  request<{ items: MemberGroupMember[]; total: number; page: number; page_size: number }>(
    `/api/admin/member-groups${query({ group_id: id, site_id: siteId || undefined, page, page_size: pageSize })}`,
  )
export const assignMemberGroup = (user_id: number, group_id: number, expires_at?: string) =>
  request("/api/admin/member-groups", { method: "POST", body: JSON.stringify({ user_id, group_id, expires_at: expires_at || null }) })
export const removeMemberGroup = (user_id: number, group_id: number) =>
  request("/api/admin/member-groups", { method: "DELETE", body: JSON.stringify({ user_id, group_id }) })


export const setSiteUserSessionLimit = (id: number, max_sessions: number) =>
  request("/api/admin/site-users", { method: "PATCH", body: JSON.stringify({ id, max_sessions }) })
export const revokeSiteUserSessions = (id: number) =>
  request("/api/admin/site-users", { method: "PATCH", body: JSON.stringify({ id, revoke_sessions: true }) })
export const resetSiteUserPassword = (id: number, password: string, siteId?: number) =>
  request(`/api/admin/site-users${siteId ? `?site_id=${siteId}` : ""}`, {
    method: "PATCH",
    body: JSON.stringify({ id, password }),
  })


export type GeographyDataset = { id: number; version: string; created_at: string; countries: number; regions: number; cities: number; active: boolean }
export type GeographyStatus = { datasets: GeographyDataset[]; job: { running: boolean; stage: string; error?: string }; source: string; license: string }
export const getGeographyStatus = () => request<GeographyStatus>("/api/admin/geography")
export type DatabaseBackupSettings = {
  endpoint: string
  bucket: string
  region: string
  access_key: string
  automatic: boolean
  daily_at: string
  time_zone: string
}
export type DatabaseBackupStatus = DatabaseBackupSettings & {
  has_secret: boolean
  prefix: string
  running: boolean
  last_run: { at: string; source: "manual" | "automatic" | ""; state: "success" | "warning" | "failed" | ""; message: string }
}
export type DatabaseBackupObject = { key: string; at: string; size: number; recent: boolean; monthly: boolean }
export type DatabaseBackupObjectList = { items: DatabaseBackupObject[]; target: string }
type DatabaseBackupObjectSelection = { key: string; target: string }
const backupObjectsPath = "/api/admin/database-backup/objects"

export const getDatabaseBackup = () => request<DatabaseBackupStatus>("/api/admin/database-backup")
export const saveDatabaseBackup = (input: DatabaseBackupSettings & { secret: string }) =>
  request<DatabaseBackupStatus>("/api/admin/database-backup", { method: "PUT", body: JSON.stringify(input) })
export const testDatabaseBackup = (input: DatabaseBackupSettings & { secret: string }) =>
  request<{ ok: boolean }>("/api/admin/database-backup/test", { method: "POST", body: JSON.stringify(input) })
export const runDatabaseBackup = () =>
  request<{ running: boolean }>("/api/admin/database-backup/run", { method: "POST", body: "{}" })
export const getDatabaseBackupObjects = () =>
  request<DatabaseBackupObjectList>(backupObjectsPath)
export const deleteDatabaseBackupObject = (selection: DatabaseBackupObjectSelection) =>
  request<{ ok: boolean }>(backupObjectsPath, { method: "DELETE", body: JSON.stringify(selection) })
export async function prepareDatabaseBackupDownload(selection: DatabaseBackupObjectSelection) {
  const path = `${backupObjectsPath}/download`
  await request<{ ok: boolean }>(path, { method: "POST", body: JSON.stringify(selection) })
  return endpoint(`${path}${query(selection)}`)
}

export const downloadGeography = () => request("/api/admin/geography/download", { method: "POST", body: "{}" })
export const uploadGeography = (body: FormData) => request("/api/admin/geography/import", { method: "POST", body })
export const activateGeography = (id: number) => request("/api/admin/geography/activate", { method: "POST", body: JSON.stringify({ id }) })

export type MemberLoginConfig = { enabled: boolean; auto_register: boolean; client_id: string; secret_set: boolean; revision: string }
export type MemberLoginCallback = { site_id: number; site_name: string; origin: string; url: string }
export type LegacyMemberLogin = { site_id: number; site_name: string; client_id: string; revision: string }
export type MemberLoginStatus = { config: MemberLoginConfig; callbacks: MemberLoginCallback[]; legacy_configs: LegacyMemberLogin[]; key_configured: boolean; key_can_initialize: boolean; secret_readable: boolean }
export const getMemberLogin = (provider = "google") => request<MemberLoginStatus>(`/api/admin/member-login?provider=${provider}`)
export const saveMemberLogin = (config: MemberLoginConfig, secret: string, provider = "google") => request(`/api/admin/member-login?provider=${provider}`, { method: "PUT", body: JSON.stringify({ enabled: config.enabled, auto_register: config.auto_register, client_id: config.client_id, revision: config.revision, secret }) })
export const initializeMemberLoginKey = (mode: "generate" | "import", key: string) => request("/api/admin/member-login/key", { method: "POST", body: JSON.stringify({ mode, key }) })
export const testMemberLogin = (provider = "google") => request<{ url: string }>(`/api/admin/member-login/test?provider=${provider}`, { method: "POST", body: "{}" })
export const migrateMemberLogin = (source: LegacyMemberLogin) => request("/api/admin/member-login/migrate", { method: "POST", body: JSON.stringify({ site_id: source.site_id, revision: source.revision }) })
export async function exportMemberLoginKey() {
  const response = await fetch(endpoint("/api/admin/member-login/key/export"), { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: "{}" })
  if (!response.ok) throw new Error(getErrorMessage(await response.json().catch(() => null), "密钥备份失败"))
  return response.blob()
}

export type MailConfig = { enabled: boolean; support_email: string; host: string; port: number; tls: "tls" | "starttls"; username: string; from_address: string; from_name: string; password_set: boolean; revision: string }
export type MailSettingsStatus = { config: MailConfig; key_configured: boolean; key_can_initialize: boolean; secret_readable: boolean }
export const getMailSettings = () => request<MailSettingsStatus>("/api/admin/mail")
export const saveMailSettings = (config: MailConfig, password: string) => request("/api/admin/mail", { method: "PUT", body: JSON.stringify({ ...config, password }) })
export const testMailSettings = (email: string) => request("/api/admin/mail/test", { method: "POST", body: JSON.stringify({ email }) })

export type Shipment = { notice_status?: string; id: string; method: string; carrier: string; tracking_number: string; tracking_url: string; shipped_at: string; note: string; internal_note: string; items: {line_number: number; quantity: number}[] }
export type ShipmentInput = Omit<Shipment, "id" | "notice_status"> & { revision: number; idempotency_key: string; reason: string }
export type OrderEvent = {id: number; actor: string; action: string; detail: string; created_at: string}
export const listManagedOrders = (page: number, status: string, q: string) => request<{items: CommerceOrder[]}>(`/api/admin/orders?page=${page}&status=${encodeURIComponent(status)}&q=${encodeURIComponent(q)}`)
export const getManagedOrder = (id: string) => request<CommerceOrder>(`/api/admin/orders/${encodeURIComponent(id)}`)
export const manageOrder = (id: string, action: string, body: unknown, method = "POST") => request<CommerceOrder>(`/api/admin/orders/${encodeURIComponent(id)}/${action}`, {method, body: JSON.stringify(body)})

export const getOrderCarriers = () => request<{items: string[]}>("/api/admin/orders/carriers")

export type OrderCreationChannel = { id: number; name: string; currency: string; public_url: string; sandbox: boolean }
export type ManualOrderInput = {
  account_id: number; customer_name: string; email: string; language: string
  address: CommerceOrder["address"]
  items: { variant_id?: number; currency?: string; name: string; kind: CommerceOffer["kind"]; price: string; quantity: number; image_url: string }[]
}
export const getOrderCreationOptions = () => request<{items: OrderCreationChannel[]}>("/api/admin/orders/creation-options")
export type OrderCatalogVariant = CommerceOffer & { pricing_unavailable?: boolean }
export const searchOrderCatalog = (accountId: number, q: string, page: number) => request<{items: OrderCatalogVariant[]; has_more: boolean}>(`/api/admin/orders/catalog?account_id=${accountId}&q=${encodeURIComponent(q)}&page=${page}`)
export const createManagedOrder = (input: ManualOrderInput, key: string) => request<CommerceOrder>("/api/admin/orders", { method: "POST", headers: { "Idempotency-Key": key }, body: JSON.stringify(input) })
export const issueOrderPaymentLink = (order: CommerceOrder) => request<{payment_url: string}>(`/api/admin/orders/${encodeURIComponent(order.id)}/payment-link`, { method: "POST", body: JSON.stringify({ revision: order.revision }) })
