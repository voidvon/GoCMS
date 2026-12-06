import { useEffect, useMemo, useRef, useState, type MouseEvent } from "react"
import { geoNaturalEarth1, geoPath } from "d3-geo"
import type { Feature, FeatureCollection, Geometry } from "geojson"
import { feature } from "topojson-client"
import type { GeometryCollection, Topology } from "topojson-specification"
import worldAtlas from "world-atlas/countries-110m.json"
import { ArrowLeft, Globe, LoaderCircle, MapPin } from "lucide-react"

import {
  getAccessLogGeo,
  type AccessLogGeoCountryStat,
  type AccessLogGeoMode,
  type AccessLogGeoSummary,
} from "@/lib/api"
import { getErrorMessage } from "@/lib/errors"
import { atlasFeatureToAlpha2, formatCityLabel, formatCountryName } from "@/lib/geo"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { ScrollArea } from "@/components/ui/scroll-area"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"

type GeoMetric = "visitors" | "visits"

type WorldAtlasTopology = Topology<{
  countries: GeometryCollection<{ name?: string }>
}>

type MapCountryShape = {
  key: string
  code: string
  fallbackName: string
  d: string
}

const MAP_WIDTH = 800
const MAP_HEIGHT = 400

const modeOptions: { value: AccessLogGeoMode; label: string }[] = [
  { value: "visitors", label: "真实访客" },
  { value: "all", label: "全部请求" },
  { value: "errors", label: "错误与探测" },
  { value: "bots", label: "搜索引擎 / 爬虫" },
]

const metricOptions: { value: GeoMetric; label: string }[] = [
  { value: "visitors", label: "按访客 IP" },
  { value: "visits", label: "按访问次数" },
]

const BLUE_RAMP = [
  "fill-sky-200 dark:fill-sky-950",
  "fill-sky-300 dark:fill-sky-800",
  "fill-sky-400 dark:fill-sky-600",
  "fill-blue-500 dark:fill-sky-500",
  "fill-blue-700 dark:fill-sky-400",
]

const ERROR_RAMP = [
  "fill-amber-200 dark:fill-amber-950",
  "fill-amber-300 dark:fill-amber-800",
  "fill-orange-400 dark:fill-orange-700",
  "fill-orange-500 dark:fill-orange-500",
  "fill-red-600 dark:fill-red-500",
]

const BLUE_SWATCHES = [
  "bg-sky-200 dark:bg-sky-950",
  "bg-sky-300 dark:bg-sky-800",
  "bg-sky-400 dark:bg-sky-600",
  "bg-blue-500 dark:bg-sky-500",
  "bg-blue-700 dark:bg-sky-400",
]

const ERROR_SWATCHES = [
  "bg-amber-200 dark:bg-amber-950",
  "bg-amber-300 dark:bg-amber-800",
  "bg-orange-400 dark:bg-orange-700",
  "bg-orange-500 dark:bg-orange-500",
  "bg-red-600 dark:bg-red-500",
]

const WORLD_SHAPES: MapCountryShape[] = (() => {
  const topology = worldAtlas as unknown as WorldAtlasTopology
  const rawCollection = feature(topology, topology.objects.countries) as FeatureCollection<Geometry, { name?: string }>
  // Exclude Antarctica (ISO numeric 010) so inhabited continents fill the frame cleanly.
  const filteredFeatures: Feature<Geometry, { name?: string }>[] = rawCollection.features.filter(
    (item) => String(item.id ?? "").padStart(3, "0") !== "010",
  )
  const collection: FeatureCollection<Geometry, { name?: string }> = {
    type: "FeatureCollection",
    features: filteredFeatures,
  }
  const projection = geoNaturalEarth1().fitExtent([[12, 12], [MAP_WIDTH - 12, MAP_HEIGHT - 12]], collection)
  const pathGenerator = geoPath(projection)
  const shapes: MapCountryShape[] = []
  for (let index = 0; index < filteredFeatures.length; index++) {
    const item = filteredFeatures[index]
    const d = pathGenerator(item)
    if (!d) continue
    const fallbackName = item.properties?.name ?? ""
    const code = atlasFeatureToAlpha2(item.id, fallbackName)
    shapes.push({
      key: `${code || "region"}-${index}`,
      code,
      fallbackName,
      d,
    })
  }
  return shapes
})()

function formatNumber(value: number) {
  return new Intl.NumberFormat("zh-CN").format(value)
}

function formatPercent(value: number, total: number) {
  if (total <= 0 || value <= 0) return "0%"
  const ratio = (value / total) * 100
  if (ratio < 0.1) return "<0.1%"
  return `${ratio >= 10 ? ratio.toFixed(0) : ratio.toFixed(1)}%`
}

function heatLevel(value: number, maxValue: number): number {
  if (value <= 0 || maxValue <= 0) return -1
  // Square-root scale keeps medium-traffic regions visually distinct alongside a dominant country.
  const ratio = Math.sqrt(value / maxValue)
  if (ratio <= 0.2) return 0
  if (ratio <= 0.4) return 1
  if (ratio <= 0.6) return 2
  if (ratio <= 0.8) return 3
  return 4
}

export function VisitorGeoMap({
  siteId,
  timeWindow,
  windowLabel,
  revision,
}: {
  siteId?: number
  timeWindow: string
  windowLabel: string
  revision: number
}) {
  const [mode, setMode] = useState<AccessLogGeoMode>("visitors")
  const [metric, setMetric] = useState<GeoMetric>("visitors")
  const [loadedKey, setLoadedKey] = useState("")
  const [error, setError] = useState("")
  const [summary, setSummary] = useState<AccessLogGeoSummary | null>(null)
  const [selectedCode, setSelectedCode] = useState("")
  const [hoveredCode, setHoveredCode] = useState("")
  const [tooltip, setTooltip] = useState<{ code: string; fallbackName: string; x: number; y: number; width: number } | null>(null)
  const mapBoxRef = useRef<HTMLDivElement | null>(null)

  const requestKey = siteId ? `${siteId}|${timeWindow}|${mode}|${revision}` : ""
  const loading = !!requestKey && loadedKey !== requestKey

  useEffect(() => {
    if (!siteId || !requestKey) return
    const controller = new AbortController()
    getAccessLogGeo(
      { window: timeWindow, mode },
      { signal: controller.signal, headers: { "X-Site-Id": String(siteId) } },
    )
      .then((data) => {
        if (controller.signal.aborted) return
        setSummary(data)
        setError("")
        setSelectedCode((previous) =>
          previous && data.countries.some((country) => country.country_code === previous) ? previous : "",
        )
      })
      .catch((loadError: unknown) => {
        if (!controller.signal.aborted) {
          setError(getErrorMessage(loadError, "访客地区分布加载失败"))
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoadedKey(requestKey)
      })
    return () => {
      controller.abort()
    }
  }, [siteId, timeWindow, mode, revision, requestKey])

  const rankedCountries = useMemo(() => {
    const list = summary?.countries ?? []
    return [...list].sort((a, b) => {
      const primaryDiff = metric === "visitors" ? b.visitors - a.visitors : b.visits - a.visits
      if (primaryDiff !== 0) return primaryDiff
      const secondaryDiff = metric === "visitors" ? b.visits - a.visits : b.visitors - a.visitors
      if (secondaryDiff !== 0) return secondaryDiff
      return a.country_code.localeCompare(b.country_code)
    })
  }, [summary, metric])

  const countryMap = useMemo(() => {
    const map = new Map<string, AccessLogGeoCountryStat>()
    for (const item of rankedCountries) {
      map.set(item.country_code, item)
    }
    return map
  }, [rankedCountries])

  const maxValue = useMemo(() => {
    let highest = 0
    for (const item of rankedCountries) {
      const current = metric === "visitors" ? item.visitors : item.visits
      if (current > highest) highest = current
    }
    return highest
  }, [rankedCountries, metric])

  const locatedTotal = summary
    ? (metric === "visitors" ? summary.located_visitors : summary.located_visits)
    : 0
  const unknownTotal = summary
    ? (metric === "visitors" ? summary.unknown_visitors : summary.unknown_visits)
    : 0
  const totalCount = summary
    ? (metric === "visitors" ? summary.total_visitors : summary.total_visits)
    : 0

  const isErrorMode = mode === "errors"
  const ramp = isErrorMode ? ERROR_RAMP : BLUE_RAMP
  const swatches = isErrorMode ? ERROR_SWATCHES : BLUE_SWATCHES
  const barColor = isErrorMode ? "bg-orange-500 dark:bg-orange-400" : "bg-blue-500 dark:bg-sky-400"
  const activeCountry = selectedCode ? countryMap.get(selectedCode) ?? null : null
  const tooltipCountry = tooltip?.code ? countryMap.get(tooltip.code) ?? null : null

  function handlePointerMove(event: MouseEvent<SVGPathElement>, shape: MapCountryShape) {
    const box = mapBoxRef.current?.getBoundingClientRect()
    if (!box) return
    setHoveredCode(shape.code)
    setTooltip({
      code: shape.code,
      fallbackName: shape.fallbackName,
      x: event.clientX - box.left,
      y: event.clientY - box.top,
      width: box.width,
    })
  }

  function handlePointerLeave() {
    setHoveredCode("")
    setTooltip(null)
  }

  function handleCountryClick(code: string) {
    if (!code || !countryMap.has(code)) return
    setSelectedCode((previous) => (previous === code ? "" : code))
  }

  const metricUnit = metric === "visitors" ? "位访客" : "次访问"

  return (
    <Card>
      <CardHeader className="gap-1.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <Globe className="size-4 shrink-0 text-muted-foreground" />
            <CardTitle className="shrink-0 text-base">访客地理分布</CardTitle>
            {summary && summary.countries.length > 0 ? (
              <Badge variant="secondary" className="shrink-0 font-normal">
                {formatNumber(summary.countries.length)} 个国家 / 地区
              </Badge>
            ) : null}
          </div>
          <div className="ms-auto flex flex-wrap items-center gap-2">
            <Select items={modeOptions} value={mode} onValueChange={(value) => { if (value) setMode(value) }}>
              <SelectTrigger size="sm" className="w-[140px]" aria-label="流量类型">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {modeOptions.map((option) => (
                  <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select items={metricOptions} value={metric} onValueChange={(value) => { if (value) setMetric(value) }}>
              <SelectTrigger size="sm" className="w-[125px]" aria-label="统计口径">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {metricOptions.map((option) => (
                  <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </div>
        <CardDescription className="text-xs">
          {windowLabel}来源地热力图（由可信代理 / Cloudflare 位置标头自动识别）
        </CardDescription>
      </CardHeader>

      <CardContent className="space-y-4">
        {error ? <p className="text-xs text-destructive">{error}</p> : null}

        <div className="grid gap-4 lg:grid-cols-3">
          <div className="flex flex-col justify-between rounded-lg border bg-muted/20 p-3 lg:col-span-2">
            <div ref={mapBoxRef} className="relative w-full select-none">
              {loading && !summary ? (
                <div className="flex aspect-[2/1] w-full items-center justify-center text-muted-foreground">
                  <LoaderCircle className="size-5 animate-spin" />
                </div>
              ) : (
                <svg
                  viewBox={`0 0 ${MAP_WIDTH} ${MAP_HEIGHT}`}
                  role="img"
                  aria-label="全球访客分布热力图"
                  className={`block h-auto w-full transition-opacity ${loading ? "opacity-60" : "opacity-100"}`}
                >
                  {WORLD_SHAPES.map((shape) => {
                    const stat = shape.code ? countryMap.get(shape.code) : undefined
                    const value = stat ? (metric === "visitors" ? stat.visitors : stat.visits) : 0
                    const level = heatLevel(value, maxValue)
                    const isHighlighted = !!shape.code && (shape.code === hoveredCode || shape.code === selectedCode)
                    const fillClass = level >= 0
                      ? ramp[level]
                      : "fill-muted/80 dark:fill-muted/40"
                    const strokeClass = isHighlighted
                      ? "stroke-foreground"
                      : "stroke-background"
                    return (
                      <path
                        key={shape.key}
                        d={shape.d}
                        strokeWidth={isHighlighted ? 1.15 : 0.45}
                        vectorEffect="non-scaling-stroke"
                        className={`${fillClass} ${strokeClass} transition-colors duration-150 ${stat ? "cursor-pointer" : "cursor-default"}`}
                        onMouseMove={(event) => handlePointerMove(event, shape)}
                        onMouseLeave={handlePointerLeave}
                        onClick={() => handleCountryClick(shape.code)}
                      />
                    )
                  })}
                </svg>
              )}

              {tooltip ? (
                <div
                  className="pointer-events-none absolute z-30 min-w-44 max-w-60 rounded-lg border bg-popover/95 px-3 py-2 text-xs text-popover-foreground shadow-md backdrop-blur-xs"
                  style={{
                    left: tooltip.x > tooltip.width * 0.6 ? undefined : Math.min(tooltip.x + 12, Math.max(tooltip.width - 180, 8)),
                    right: tooltip.x > tooltip.width * 0.6 ? Math.max(tooltip.width - tooltip.x + 12, 8) : undefined,
                    top: Math.max(tooltip.y - 12, 8),
                  }}
                >
                  <div className="flex items-center justify-between gap-2 font-medium">
                    <span>{formatCountryName(tooltip.code, tooltip.fallbackName)}</span>
                    {tooltip.code ? <span className="font-mono text-[11px] text-muted-foreground">{tooltip.code}</span> : null}
                  </div>
                  {tooltipCountry ? (
                    <div className="mt-1.5 space-y-1">
                      <div className="flex items-center justify-between gap-3 text-muted-foreground">
                        <span>访客 IP</span>
                        <span className="font-mono font-medium text-foreground">
                          {formatNumber(tooltipCountry.visitors)} ({formatPercent(tooltipCountry.visitors, summary?.located_visitors ?? 0)})
                        </span>
                      </div>
                      <div className="flex items-center justify-between gap-3 text-muted-foreground">
                        <span>访问次数</span>
                        <span className="font-mono font-medium text-foreground">
                          {formatNumber(tooltipCountry.visits)} ({formatPercent(tooltipCountry.visits, summary?.located_visits ?? 0)})
                        </span>
                      </div>
                      {tooltipCountry.top_cities.length > 0 ? (
                        <div className="mt-1.5 border-t pt-1.5">
                          <p className="mb-1 text-[11px] text-muted-foreground">热门城市</p>
                          <div className="space-y-0.5">
                            {tooltipCountry.top_cities.slice(0, 3).map((city) => (
                              <div key={`${city.region}-${city.city}`} className="flex items-center justify-between gap-2 text-[11px]">
                                <span className="truncate">{formatCityLabel(city.region, city.city)}</span>
                                <span className="shrink-0 font-mono text-muted-foreground">
                                  {formatNumber(metric === "visitors" ? city.visitors : city.visits)}
                                </span>
                              </div>
                            ))}
                          </div>
                        </div>
                      ) : null}
                    </div>
                  ) : (
                    <p className="mt-1 text-muted-foreground">当前时间范围内暂无记录</p>
                  )}
                </div>
              ) : null}
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t pt-2.5 text-xs text-muted-foreground">
              <div className="flex items-center gap-2">
                <span>低</span>
                <div className="flex items-center gap-1" aria-hidden="true">
                  <span className="h-2.5 w-4 rounded-xs border bg-muted/80 dark:bg-muted/40" />
                  {swatches.map((swatch, index) => (
                    <span key={index} className={`h-2.5 w-4 rounded-xs ${swatch}`} />
                  ))}
                </div>
                <span>高</span>
                {maxValue > 0 ? (
                  <span className="ms-1 font-mono text-[11px]">峰值 {formatNumber(maxValue)}</span>
                ) : null}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {summary ? (
                  <span>
                    已定位 {formatNumber(locatedTotal)} / {formatNumber(totalCount)} {metricUnit}
                    {unknownTotal > 0 ? `（${formatNumber(unknownTotal)} 未携带地区标头）` : ""}
                  </span>
                ) : null}
              </div>
            </div>
          </div>

          <div className="flex h-[340px] min-h-0 flex-col rounded-lg border bg-card lg:h-auto lg:max-h-[420px]">
            {activeCountry ? (
              <>
                <div className="flex items-center justify-between gap-2 border-b px-3.5 py-2.5">
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5">
                      <MapPin className="size-3.5 shrink-0 text-muted-foreground" />
                      <span className="truncate text-sm font-medium">{formatCountryName(activeCountry.country_code)}</span>
                      <Badge variant="outline" className="font-mono text-[10px]">{activeCountry.country_code}</Badge>
                    </div>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      {formatNumber(activeCountry.visitors)} 位访客 · {formatNumber(activeCountry.visits)} 次访问
                    </p>
                  </div>
                  <Button variant="ghost" size="xs" onClick={() => setSelectedCode("")}>
                    <ArrowLeft className="size-3.5" />
                    全球
                  </Button>
                </div>
                <ScrollArea className="min-h-0 flex-1" contentClassName="space-y-2.5 p-3.5">
                  {activeCountry.top_cities.length > 0 ? (
                    activeCountry.top_cities.map((city, index) => {
                      const count = metric === "visitors" ? city.visitors : city.visits
                      const countryTotal = metric === "visitors" ? activeCountry.visitors : activeCountry.visits
                      const width = countryTotal > 0 ? Math.max(4, Math.round((count / countryTotal) * 100)) : 0
                      return (
                        <div key={`${city.region}-${city.city}-${index}`} className="space-y-1">
                          <div className="flex items-center justify-between gap-2 text-xs">
                            <span className="truncate font-medium" title={formatCityLabel(city.region, city.city)}>
                              {formatCityLabel(city.region, city.city)}
                            </span>
                            <span className="shrink-0 font-mono text-muted-foreground">
                              {formatNumber(count)} · {formatPercent(count, countryTotal)}
                            </span>
                          </div>
                          <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                            <div className={`h-full rounded-full ${barColor}`} style={{ width: `${width}%` }} />
                          </div>
                        </div>
                      )
                    })
                  ) : (
                    <div className="space-y-1.5 py-4 text-xs leading-5 text-muted-foreground">
                      <p>该国家/地区暂无省市明细。</p>
                      <p>在 Cloudflare 控制台开启 Managed Transforms → Add visitor location headers 后，新请求将自动记录省市信息。</p>
                    </div>
                  )}
                </ScrollArea>
              </>
            ) : (
              <>
                <div className="flex items-center justify-between border-b px-3.5 py-2.5">
                  <span className="text-sm font-medium">来源国家 / 地区排行</span>
                  <span className="text-xs text-muted-foreground">点击查看城市</span>
                </div>
                {loading && !summary ? (
                  <div className="flex flex-1 items-center justify-center text-muted-foreground">
                    <LoaderCircle className="size-5 animate-spin" />
                  </div>
                ) : rankedCountries.length === 0 ? (
                  <div className="flex flex-1 flex-col justify-center gap-2 p-4 text-xs leading-5 text-muted-foreground">
                    <p className="font-medium text-foreground">当前时间范围内暂无地区数据</p>
                    <p>
                      系统会自动读取可信代理转发的 <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">CF-IPCountry</code>、
                      <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">CF-Region</code> 与{" "}
                      <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">CF-IPCity</code> 标头。
                    </p>
                    <p>
                      在 Cloudflare 开启 IP Geolocation（及可选的 Add visitor location headers）后，新的访问流量会实时点亮世界地图。
                    </p>
                  </div>
                ) : (
                  <ScrollArea className="min-h-0 flex-1" contentClassName="space-y-1.5 p-2">
                    {rankedCountries.map((item, index) => {
                      const count = metric === "visitors" ? item.visitors : item.visits
                      const width = locatedTotal > 0 ? Math.max(3, Math.round((count / locatedTotal) * 100)) : 0
                      const active = hoveredCode === item.country_code
                      return (
                        <button
                          key={item.country_code}
                          type="button"
                          className={`w-full rounded-md px-2 py-1.5 text-left transition-colors ${active ? "bg-accent" : "hover:bg-accent/60"}`}
                          onMouseEnter={() => setHoveredCode(item.country_code)}
                          onMouseLeave={() => setHoveredCode("")}
                          onClick={() => setSelectedCode(item.country_code)}
                        >
                          <div className="flex items-center justify-between gap-2 text-xs">
                            <span className="flex min-w-0 items-center gap-1.5">
                              <span className="w-4 shrink-0 font-mono text-[11px] text-muted-foreground">{index + 1}</span>
                              <span className="truncate font-medium">{formatCountryName(item.country_code)}</span>
                              <span className="shrink-0 font-mono text-[10px] text-muted-foreground">{item.country_code}</span>
                            </span>
                            <span className="shrink-0 font-mono text-muted-foreground">
                              {formatNumber(count)} · {formatPercent(count, locatedTotal)}
                            </span>
                          </div>
                          <div className="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-muted">
                            <div className={`h-full rounded-full ${barColor}`} style={{ width: `${width}%` }} />
                          </div>
                        </button>
                      )
                    })}
                  </ScrollArea>
                )}
              </>
            )}
          </div>
        </div>
      </CardContent>
    </Card>
  )
}
