#!/usr/bin/env node
/**
 * GoCMS 端到端 HTTP 接口、多档位大表退化、全量发布抖动与过载隔离基准测试运行器（零第三方依赖）
 *
 * 用法：
 *   node scripts/bench/run-bench.mjs
 *   node scripts/bench/run-bench.mjs --scale medium
 *   node scripts/bench/run-bench.mjs --scale large --duration 2500 --out bench-large.json
 *   node scripts/bench/run-bench.mjs --duration 3000 --concurrency 50 --contents 5000 --access-logs 50000
 */

import { spawn, execFileSync } from "node:child_process"
import fs from "node:fs"
import http from "node:http"
import net from "node:net"
import os from "node:os"
import path from "node:path"
import { performance } from "node:perf_hooks"
import { fileURLToPath } from "node:url"

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, "../..")
const backendDir = path.join(repoRoot, "backend")

function parseArgs(argv) {
  const opts = {
    scale: "small",
    durationMs: 2000,
    concurrency: 50,
    rampLevels: [10, 50, 100, 200],
    contents: 0,
    accessLogs: -1,
    redirects: -1,
    sites: -1,
    members: 0,
    skipGenerate: false,
    keepSandbox: false,
    outFile: "",
  }
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === "--scale" && argv[i + 1]) opts.scale = argv[++i]
    else if (arg === "--duration" && argv[i + 1]) opts.durationMs = Number(argv[++i])
    else if (arg === "--concurrency" && argv[i + 1]) opts.concurrency = Number(argv[++i])
    else if (arg === "--ramp" && argv[i + 1]) opts.rampLevels = argv[++i].split(",").map(Number).filter(Boolean)
    else if (arg === "--contents" && argv[i + 1]) opts.contents = Number(argv[++i])
    else if (arg === "--access-logs" && argv[i + 1]) opts.accessLogs = Number(argv[++i])
    else if (arg === "--redirects" && argv[i + 1]) opts.redirects = Number(argv[++i])
    else if (arg === "--sites" && argv[i + 1]) opts.sites = Number(argv[++i])
    else if (arg === "--members" && argv[i + 1]) opts.members = Number(argv[++i])
    else if (arg === "--skip-generate") opts.skipGenerate = true
    else if (arg === "--keep") opts.keepSandbox = true
    else if (arg === "--out" && argv[i + 1]) opts.outFile = argv[++i]
  }
  return opts
}

function getFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer()
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address()
      const port = typeof addr === "object" && addr ? addr.port : 0
      srv.close((err) => (err ? reject(err) : resolve(port)))
    })
    srv.on("error", reject)
  })
}

function sampleProcessRssMiB(pid) {
  if (!pid || process.platform === "win32") return 0
  try {
    const out = execFileSync("ps", ["-o", "rss=", "-p", String(pid)], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim()
    const kib = Number.parseInt(out, 10)
    return Number.isFinite(kib) && kib > 0 ? Number((kib / 1024).toFixed(1)) : 0
  } catch {
    return 0
  }
}

function startRssMonitor(pid, intervalMs = 150) {
  let peak = sampleProcessRssMiB(pid)
  const timer = setInterval(() => {
    const cur = sampleProcessRssMiB(pid)
    if (cur > peak) peak = cur
  }, intervalMs)
  timer.unref()
  return {
    stop() {
      clearInterval(timer)
      const finalSample = sampleProcessRssMiB(pid)
      if (finalSample > peak) peak = finalSample
      return peak
    },
  }
}

function nextSyntheticIP(seq) {
  const b2 = 18 + ((seq >> 16) & 1)
  const b3 = (seq >> 8) & 0xff
  const b4 = (seq & 0xfe) | 1
  return `198.${b2}.${b3}.${b4}`
}

function sendRequest(agent, port, spec) {
  return new Promise((resolve) => {
    const t0 = performance.now()
    const bodyBuf = spec.body ? Buffer.from(spec.body) : null
    const headers = { ...spec.headers }
    if (bodyBuf) headers["Content-Length"] = bodyBuf.length

    const req = http.request(
      {
        hostname: "127.0.0.1",
        port,
        path: spec.path,
        method: spec.method || "GET",
        headers,
        agent,
        timeout: 15000,
      },
      (res) => {
        res.resume()
        res.on("end", () => {
          resolve({
            status: res.statusCode || 0,
            headers: res.headers,
            latencyMs: performance.now() - t0,
            error: null,
          })
        })
      }
    )
    req.on("timeout", () => {
      req.destroy(new Error("timeout"))
    })
    req.on("error", (err) => {
      resolve({ status: 0, headers: {}, latencyMs: performance.now() - t0, error: err.message })
    })
    if (bodyBuf) req.write(bodyBuf)
    req.end()
  })
}

function waitForPublishIdle(port, adminCookie, timeoutMs = 90000) {
  return new Promise((resolve) => {
    const deadline = Date.now() + timeoutMs
    const poll = () => {
      if (Date.now() >= deadline) return resolve()
      const req = http.request(
        {
          hostname: "127.0.0.1",
          port,
          path: "/api/admin/publish",
          method: "GET",
          headers: { Cookie: adminCookie },
          timeout: 5000,
        },
        (res) => {
          let buf = ""
          res.setEncoding("utf8")
          res.on("data", (c) => (buf += c))
          res.on("end", () => {
            try {
              const parsed = JSON.parse(buf)
              if (parsed.state !== "running") return resolve()
            } catch {
              return resolve()
            }
            setTimeout(poll, 200)
          })
        }
      )
      req.on("error", () => resolve())
      req.end()
    }
    poll()
  })
}

async function waitForHealth(port, timeoutMs = 15000) {
  const agent = new http.Agent({ keepAlive: false })
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const res = await sendRequest(agent, port, { path: "/api/health" })
    if (res.status === 200) {
      agent.destroy()
      return
    }
    await new Promise((r) => setTimeout(r, 150))
  }
  agent.destroy()
  throw new Error(`Timed out waiting for GoCMS health endpoint on 127.0.0.1:${port}`)
}

function computeStats(name, concurrency, elapsedMs, latencies, okCount, errCount, statusBuckets, peakRssMiB) {
  latencies.sort((a, b) => a - b)
  const total = latencies.length
  const pct = (q) => (total === 0 ? 0 : latencies[Math.min(total - 1, Math.floor((total - 1) * q))])
  const sum = latencies.reduce((acc, v) => acc + v, 0)
  return {
    name,
    concurrency,
    requests: total,
    ok: okCount,
    errors: errCount,
    errorRatePct: total > 0 ? Number(((errCount / total) * 100).toFixed(2)) : 0,
    rps: elapsedMs > 0 ? Number(((total / elapsedMs) * 1000).toFixed(1)) : 0,
    avgMs: total > 0 ? Number((sum / total).toFixed(2)) : 0,
    p50Ms: Number(pct(0.5).toFixed(2)),
    p95Ms: Number(pct(0.95).toFixed(2)),
    p99Ms: Number(pct(0.99).toFixed(2)),
    maxMs: total > 0 ? Number(latencies[total - 1].toFixed(2)) : 0,
    peakRssMiB,
    statuses: statusBuckets,
  }
}

async function runScenario({ name, port, serverPid, concurrency, durationMs, buildRequest, isExpectedStatus }) {
  const agent = new http.Agent({ keepAlive: true, maxSockets: concurrency })
  await Promise.all(
    Array.from({ length: Math.min(concurrency, 8) }, (_, idx) => sendRequest(agent, port, buildRequest(idx + 1)))
  )

  const rssMon = startRssMonitor(serverPid)
  const latencies = []
  const statusBuckets = {}
  let okCount = 0
  let errCount = 0
  let seq = 100
  const start = performance.now()
  const deadline = start + durationMs

  const workers = Array.from({ length: concurrency }, async () => {
    while (performance.now() < deadline) {
      const id = ++seq
      const spec = buildRequest(id)
      const res = await sendRequest(agent, port, spec)
      latencies.push(res.latencyMs)
      const key = res.error ? `ERR:${res.error}` : String(res.status)
      statusBuckets[key] = (statusBuckets[key] || 0) + 1
      const check = spec.checkStatus || isExpectedStatus
      if (!res.error && check(res.status)) {
        okCount++
      } else {
        errCount++
      }
    }
  })

  await Promise.all(workers)
  const elapsedMs = performance.now() - start
  const peakRssMiB = rssMon.stop()
  agent.destroy()
  return computeStats(name, concurrency, elapsedMs, latencies, okCount, errCount, statusBuckets, peakRssMiB)
}

async function runOverloadIsolation({ port, serverPid, foregroundConcurrency, durationMs, adminPassword }) {
  const loginConcurrency = 145
  const captchaConcurrency = 80
  const floodAgent = new http.Agent({ keepAlive: true, maxSockets: loginConcurrency + captchaConcurrency })

  let running = true
  let floodSeq = 500000
  const floodStats = {
    loginOk: 0,
    loginShed503: 0,
    captchaOk: 0,
    captchaShed503: 0,
    missingRetryAfter: 0,
    unexpectedErrors: 0,
    unexpectedStatuses: {},
  }

  const loginBody = JSON.stringify({ username: "gocms", password: adminPassword })

  const loginWorkers = Array.from({ length: loginConcurrency }, async () => {
    while (running) {
      const id = ++floodSeq
      const res = await sendRequest(floodAgent, port, {
        method: "POST",
        path: "/api/admin/login",
        headers: {
          "Content-Type": "application/json",
          "X-Forwarded-For": nextSyntheticIP(id),
        },
        body: loginBody,
      })
      if (!running) break
      if (!res.error && res.status === 200) {
        floodStats.loginOk++
      } else if (!res.error && res.status === 503) {
        floodStats.loginShed503++
        if (!res.headers["retry-after"]) floodStats.missingRetryAfter++
      } else {
        floodStats.unexpectedErrors++
        const k = res.error ? `ERR:${res.error}` : String(res.status)
        floodStats.unexpectedStatuses[k] = (floodStats.unexpectedStatuses[k] || 0) + 1
      }
    }
  })

  const captchaWorkers = Array.from({ length: captchaConcurrency }, async () => {
    while (running) {
      const id = ++floodSeq
      const res = await sendRequest(floodAgent, port, {
        path: "/api/captcha/slide",
        headers: { "X-Forwarded-For": nextSyntheticIP(id) },
      })
      if (!running) break
      if (!res.error && res.status === 200) {
        floodStats.captchaOk++
      } else if (!res.error && res.status === 503) {
        floodStats.captchaShed503++
        if (!res.headers["retry-after"]) floodStats.missingRetryAfter++
      } else {
        floodStats.unexpectedErrors++
        const k = res.error ? `ERR:${res.error}` : String(res.status)
        floodStats.unexpectedStatuses[k] = (floodStats.unexpectedStatuses[k] || 0) + 1
      }
    }
  })

  // Allow flood queues to saturate before measuring foreground visitor traffic
  await new Promise((r) => setTimeout(r, 120))

  const foregroundStat = await runScenario({
    name: "Public Reads (Under DoS Flood)",
    port,
    serverPid,
    concurrency: foregroundConcurrency,
    durationMs,
    buildRequest: (seq) =>
      seq % 2 === 0
        ? { path: "/", headers: { "X-Forwarded-For": nextSyntheticIP(seq) } }
        : {
            path: `/api/content?page=${(seq % 10) + 1}&page_size=20`,
            headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
          },
    isExpectedStatus: (s) => s === 200,
  })

  running = false
  floodAgent.destroy()
  await Promise.allSettled([...loginWorkers, ...captchaWorkers])

  const totalFlood =
    floodStats.loginOk +
    floodStats.loginShed503 +
    floodStats.captchaOk +
    floodStats.captchaShed503 +
    floodStats.unexpectedErrors
  const totalShed = floodStats.loginShed503 + floodStats.captchaShed503
  floodStats.totalFloodRequests = totalFlood
  floodStats.shedRatePct = totalFlood > 0 ? Number(((totalShed / totalFlood) * 100).toFixed(2)) : 0
  floodStats.peakRssMiB = foregroundStat.peakRssMiB

  return { foregroundStat, floodStats }
}

function formatTable(rows) {
  const headers = ["Scenario", "Conc", "Reqs", "RPS", "Avg(ms)", "P50(ms)", "P95(ms)", "P99(ms)", "Err%", "RSS(MiB)"]
  const body = rows.map((r) => [
    r.name,
    String(r.concurrency),
    String(r.requests),
    r.rps.toFixed(1),
    r.avgMs.toFixed(2),
    r.p50Ms.toFixed(2),
    r.p95Ms.toFixed(2),
    r.p99Ms.toFixed(2),
    `${r.errorRatePct.toFixed(2)}%`,
    r.peakRssMiB > 0 ? r.peakRssMiB.toFixed(1) : "-",
  ])
  const widths = headers.map((h, col) => Math.max(h.length, ...body.map((row) => row[col].length)))
  const fmtRow = (cols) =>
    cols.map((val, col) => (col === 0 ? val.padEnd(widths[col]) : val.padStart(widths[col]))).join("  ")
  const sep = widths.map((w) => "-".repeat(w)).join("  ")
  return [fmtRow(headers), sep, ...body.map(fmtRow)].join("\n")
}

async function main() {
  const opts = parseArgs(process.argv.slice(2))
  const sandboxDir = fs.mkdtempSync(path.join(os.tmpdir(), "gocms-bench-"))
  const siteBin = path.join(sandboxDir, process.platform === "win32" ? "site.exe" : "site")
  let serverProc = null

  try {
    console.log(`[1/5] 正在构建压测二进制与初始化隔离沙盒 (Scale=${opts.scale}, Dir=${sandboxDir})...`)
    if (
      fs.existsSync(path.join(repoRoot, "frontend/dist")) &&
      fs.existsSync(path.join(repoRoot, "storefront/dist"))
    ) {
      execFileSync("node", [path.join(repoRoot, "scripts/sync-embedded.mjs")], { cwd: repoRoot, stdio: "inherit" })
    }
    execFileSync("go", ["build", "-tags", "nodynamic", "-o", siteBin, "./cmd/site"], {
      cwd: backendDir,
      stdio: "inherit",
    })

    const seedArgs = ["run", "-tags", "nodynamic", "./cmd/bench-seed", "-dir", sandboxDir, "-scale", opts.scale]
    if (opts.contents > 0) seedArgs.push("-contents", String(opts.contents))
    if (opts.accessLogs >= 0) seedArgs.push("-access-logs", String(opts.accessLogs))
    if (opts.redirects >= 0) seedArgs.push("-redirects", String(opts.redirects))
    if (opts.sites >= 1) seedArgs.push("-sites", String(opts.sites))
    if (opts.members > 0) seedArgs.push("-members", String(opts.members))
    if (opts.skipGenerate) seedArgs.push("-skip-generate")

    const manifestPath = execFileSync("go", seedArgs, { cwd: backendDir, encoding: "utf8" }).trim()
    const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"))
    const genFilesPerSec =
      manifest.generate_duration_ms > 0
        ? Number(((manifest.generated_files / manifest.generate_duration_ms) * 1000).toFixed(1))
        : 0

    console.log(
      `      数据规模: ${manifest.content_count} 篇双语内容 | ${manifest.access_log_count} 条访问日志 | ${manifest.redirect_count} 条重定向 | ${manifest.site_count} 个站点 | ${manifest.members.length} 个会员`
    )
    if (!opts.skipGenerate) {
      console.log(
        `      全站静态生成基线: 共输出 ${manifest.generated_files} 个文件，耗时 ${manifest.generate_duration_ms} ms (${genFilesPerSec} files/s)`
      )
    }

    const port = await getFreePort()
    console.log(`[2/5] 启动独立 GoCMS 服务进程 http://127.0.0.1:${port} ...`)
    serverProc = spawn(
      siteBin,
      [
        "-addr",
        `127.0.0.1:${port}`,
        "-db",
        manifest.database_path,
        "-root",
        manifest.web_root,
        "-data",
        manifest.data_dir,
        "-templates",
        manifest.templates_dir,
        "-assets",
        manifest.assets_dir,
      ],
      {
        env: { ...process.env, GOCMS_PAYMENT_KEY: manifest.payment_key },
        stdio: ["ignore", "pipe", "pipe"],
      }
    )

    let serverStderr = ""
    serverProc.stderr.on("data", (chunk) => {
      serverStderr += chunk.toString()
    })

    await waitForHealth(port)
    const serverPid = serverProc.pid
    const idleRssMiB = sampleProcessRssMiB(serverPid)
    console.log(`      服务就绪 (PID=${serverPid}, 初始常驻内存 RSS=${idleRssMiB.toFixed(1)} MiB)`)

    const terms = manifest.search_terms
    const members = manifest.members
    const adminConc = Math.min(opts.concurrency, 8)

    console.log(`[3/5] 执行单接口与大表退化探底压测 (Duration=${opts.durationMs}ms/场景)...`)
    const endpointSuites = [
      {
        name: "GET /api/health",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          path: "/api/health",
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET / (Static Home)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          path: "/",
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      ...(manifest.sample_exact_redirect
        ? [
            {
              name: "GET /legacy/... (Exact 301)",
              concurrency: opts.concurrency,
              buildRequest: (seq) => ({
                path: manifest.sample_exact_redirect,
                headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
              }),
              isExpectedStatus: (s) => s === 301,
            },
          ]
        : []),
      ...(manifest.sample_regex_probe
        ? [
            {
              name: "GET /old-archive... (Regex/404)",
              concurrency: opts.concurrency,
              buildRequest: (seq) =>
                seq % 2 === 0
                  ? {
                      path: manifest.sample_regex_probe,
                      headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
                      checkStatus: (s) => s === 301,
                    }
                  : {
                      path: `/unmatched-missing-route-${seq % 500}.html`,
                      headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
                      checkStatus: (s) => s === 404,
                    },
              isExpectedStatus: (s) => s === 301 || s === 404,
            },
          ]
        : []),
      {
        name: "GET /api/content (Page)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          path: `/api/content?page=${(seq % 10) + 1}&page_size=20`,
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/search?q=... (Hot)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          path: `/api/search?q=${encodeURIComponent(terms[seq % terms.length])}&page=1&page_size=20`,
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/search?q=... (Cold)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          path: `/api/search?q=DOC-${String((seq % manifest.content_count) + 1).padStart(5, "0")}&page=1&page_size=20`,
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/commerce/catalog",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          path: "/api/commerce/catalog?page=1",
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/v1/me (Auth)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => {
          const m = members[seq % members.length]
          return {
            path: "/api/v1/me",
            headers: { Cookie: m.cookie, "X-Forwarded-For": nextSyntheticIP(seq) },
          }
        },
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "POST /api/messages (Write)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => ({
          method: "POST",
          path: "/api/messages",
          headers: {
            "Content-Type": "application/x-www-form-urlencoded",
            "X-Forwarded-For": nextSyntheticIP(seq),
          },
          body: `title=Bench+${seq}&name=Visitor&phone=13800000000&content=End+to+end+concurrency+test`,
        }),
        isExpectedStatus: (s) => s === 201,
      },
      {
        name: "POST /api/commerce/orders (Tx)",
        concurrency: opts.concurrency,
        buildRequest: (seq) => {
          const m = members[seq % members.length]
          return {
            method: "POST",
            path: "/api/commerce/orders",
            headers: {
              "Content-Type": "application/json",
              Cookie: m.cookie,
              "Idempotency-Key": `e2e-order-idem-key-${m.id}-${String(seq).padStart(8, "0")}`,
              "X-Forwarded-For": nextSyntheticIP(seq),
            },
            body: JSON.stringify({
              offer_id: manifest.offer_id,
              quantity: 1,
              email: `${m.username}@example.test`,
              customer_name: `Buyer ${m.id}`,
              address: {
                street: "100 Main St",
                city: "Austin",
                state: "TX",
                postcode: "78701",
                country: "US",
              },
            }),
          }
        },
        isExpectedStatus: (s) => s === 201,
      },
      {
        name: "GET /api/admin/stats (Cached)",
        concurrency: opts.concurrency,
        buildRequest: () => ({
          path: "/api/admin/stats?include_top=false",
          headers: { Cookie: manifest.admin_cookie },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/admin/stats (Cold Top)",
        concurrency: adminConc,
        buildRequest: () => ({
          path: "/api/admin/stats?window=24h",
          headers: { Cookie: manifest.admin_cookie },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/admin/access-logs/errors",
        concurrency: adminConc,
        buildRequest: () => ({
          path: "/api/admin/access-logs/errors?window=24h",
          headers: { Cookie: manifest.admin_cookie },
        }),
        isExpectedStatus: (s) => s === 200,
      },
    ]

    const endpointResults = []
    for (const item of endpointSuites) {
      if (opts.skipGenerate && item.name.includes("Static Home")) continue
      const stat = await runScenario({
        name: item.name,
        port,
        serverPid,
        concurrency: item.concurrency,
        durationMs: opts.durationMs,
        buildRequest: item.buildRequest,
        isExpectedStatus: item.isExpectedStatus,
      })
      endpointResults.push(stat)
    }

    console.log(`\n=== 单接口与大表退化基准结果 (Scale = ${manifest.scale}) ===`)
    console.log(formatTable(endpointResults))

    console.log(`\n[4/5] 执行混合流量阶梯并发与后台全量发布干扰压测 (Ramp-up: ${opts.rampLevels.join(" -> ")})...`)
    const homePath = opts.skipGenerate ? "/api/health" : "/"
    const buildMixed = (seq) => {
      const b = seq % 20
      const xff = nextSyntheticIP(seq)
      if (b < 7) {
        return { path: homePath, headers: { "X-Forwarded-For": xff }, checkStatus: (s) => s === 200 }
      }
      if (b < 12) {
        return {
          path: `/api/content?page=${(seq % 10) + 1}&page_size=20`,
          headers: { "X-Forwarded-For": xff },
          checkStatus: (s) => s === 200,
        }
      }
      if (b < 16) {
        const q = terms[seq % terms.length]
        return {
          path: `/api/search?q=${q}&page=1&page_size=20`,
          headers: { "X-Forwarded-For": xff },
          checkStatus: (s) => s === 200,
        }
      }
      if (b < 18) {
        return { path: "/api/commerce/catalog?page=1", headers: { "X-Forwarded-For": xff }, checkStatus: (s) => s === 200 }
      }
      if (b === 18) {
        const m = members[seq % members.length]
        return { path: "/api/v1/me", headers: { Cookie: m.cookie, "X-Forwarded-For": xff }, checkStatus: (s) => s === 200 }
      }
      return {
        method: "POST",
        path: "/api/messages",
        headers: { "Content-Type": "application/x-www-form-urlencoded", "X-Forwarded-For": xff },
        body: `title=Ramp+${seq}&name=Visitor&phone=13900000000&content=Mixed+ramp+write`,
        checkStatus: (s) => s === 201,
      }
    }

    const rampResults = []
    for (const level of opts.rampLevels) {
      const stat = await runScenario({
        name: `Mixed Traffic (c=${level})`,
        port,
        serverPid,
        concurrency: level,
        durationMs: opts.durationMs,
        buildRequest: buildMixed,
        isExpectedStatus: (s) => s === 200,
      })
      rampResults.push(stat)
    }

    if (!opts.skipGenerate) {
      const adminAgent = new http.Agent({ keepAlive: true, maxSockets: 2 })
      let publishLoopActive = true
      const publishLoop = (async () => {
        while (publishLoopActive) {
          await sendRequest(adminAgent, port, {
            method: "POST",
            path: "/api/admin/publish",
            headers: { Cookie: manifest.admin_cookie },
          })
          await new Promise((r) => setTimeout(r, 150))
        }
      })()

      const publishMixedStat = await runScenario({
        name: "Mixed (During Full Publish)",
        port,
        serverPid,
        concurrency: opts.concurrency,
        durationMs: opts.durationMs,
        buildRequest: buildMixed,
        isExpectedStatus: (s) => s === 200,
      })
      publishLoopActive = false
      adminAgent.destroy()
      await publishLoop
      await waitForPublishIdle(port, manifest.admin_cookie)
      rampResults.push(publishMixedStat)
    }

    console.log(`\n=== 混合流量阶梯并发与全站发布干扰结果 ===`)
    console.log(formatTable(rampResults))

    console.log(`\n[5/5] 执行过载保护与故障隔离压测 (Argon2id + 验证码 225 并发洪泛下的正常访问隔离)...`)
    const { foregroundStat, floodStats } = await runOverloadIsolation({
      port,
      serverPid,
      foregroundConcurrency: opts.concurrency,
      durationMs: opts.durationMs,
      adminPassword: manifest.admin_password,
    })

    console.log(`\n=== 过载保护与故障隔离结果 ===`)
    console.log(formatTable([foregroundStat]))
    console.log(
      `      洪泛拦截统计: 总洪泛请求=${floodStats.totalFloodRequests} | 登录放行(200)=${floodStats.loginOk}, 限流卸载(503)=${floodStats.loginShed503} | 验证码放行(200)=${floodStats.captchaOk}, 限流卸载(503)=${floodStats.captchaShed503}`
    )
    console.log(
      `      防雪崩合规性: 卸载比例=${floodStats.shedRatePct}% | 缺失 Retry-After=${floodStats.missingRetryAfter} | 非预期错误=${floodStats.unexpectedErrors} | 洪泛峰值 RSS=${floodStats.peakRssMiB.toFixed(1)} MiB`
    )

    const allRows = [...endpointResults, ...rampResults, foregroundStat]
    const globalPeakRssMiB = Math.max(idleRssMiB, ...allRows.map((r) => r.peakRssMiB || 0))
    console.log(`\n全流程服务端峰值内存 (Global Peak RSS): ${globalPeakRssMiB.toFixed(1)} MiB`)

    if (opts.outFile) {
      const report = {
        generatedAt: new Date().toISOString(),
        platform: `${os.platform()}-${os.arch()}`,
        cpus: os.cpus()[0]?.model || "unknown",
        scale: manifest.scale,
        dataset: {
          contents: manifest.content_count,
          accessLogs: manifest.access_log_count,
          redirects: manifest.redirect_count,
          sites: manifest.site_count,
          members: manifest.members.length,
          generatedFiles: manifest.generated_files,
          generateDurationMs: manifest.generate_duration_ms,
          generateFilesPerSec: genFilesPerSec,
        },
        memory: {
          idleRssMiB,
          globalPeakRssMiB,
        },
        config: opts,
        endpoints: endpointResults,
        rampUp: rampResults,
        overloadIsolation: {
          foreground: foregroundStat,
          flood: floodStats,
        },
      }
      fs.writeFileSync(opts.outFile, JSON.stringify(report, null, 2))
      console.log(`报告已导出至: ${opts.outFile}`)
    }

    if (serverStderr && process.env.DEBUG_BENCH) {
      console.log("\n--- Server Logs ---\n" + serverStderr)
    }
  } finally {
    if (serverProc && !serverProc.killed) {
      serverProc.kill("SIGTERM")
      await new Promise((resolve) => {
        const timer = setTimeout(() => {
          serverProc.kill("SIGKILL")
          resolve()
        }, 4000)
        serverProc.once("exit", () => {
          clearTimeout(timer)
          resolve()
        })
      })
    }
    if (!opts.keepSandbox) {
      fs.rmSync(sandboxDir, { recursive: true, force: true })
    } else {
      console.log(`\n已保留沙盒目录供分析: ${sandboxDir}`)
    }
  }
}

main().catch((err) => {
  console.error("基准测试失败:", err)
  process.exit(1)
})
