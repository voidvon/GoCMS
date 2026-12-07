#!/usr/bin/env node
/**
 * GoCMS 端到端 HTTP 接口与阶梯并发基准测试运行器（零第三方依赖）
 *
 * 用法：
 *   node scripts/bench/run-bench.mjs
 *   node scripts/bench/run-bench.mjs --duration 3000 --concurrency 50 --contents 3000
 *   node scripts/bench/run-bench.mjs --keep --out bench-report.json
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
    durationMs: 2000,
    concurrency: 50,
    rampLevels: [10, 50, 100, 200],
    contents: 2000,
    members: 512,
    keepSandbox: false,
    outFile: "",
  }
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === "--duration" && argv[i + 1]) opts.durationMs = Number(argv[++i])
    else if (arg === "--concurrency" && argv[i + 1]) opts.concurrency = Number(argv[++i])
    else if (arg === "--ramp" && argv[i + 1]) opts.rampLevels = argv[++i].split(",").map(Number).filter(Boolean)
    else if (arg === "--contents" && argv[i + 1]) opts.contents = Number(argv[++i])
    else if (arg === "--members" && argv[i + 1]) opts.members = Number(argv[++i])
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
        timeout: 10000,
      },
      (res) => {
        res.resume()
        res.on("end", () => {
          resolve({ status: res.statusCode || 0, latencyMs: performance.now() - t0, error: null })
        })
      }
    )
    req.on("timeout", () => {
      req.destroy(new Error("timeout"))
    })
    req.on("error", (err) => {
      resolve({ status: 0, latencyMs: performance.now() - t0, error: err.message })
    })
    if (bodyBuf) req.write(bodyBuf)
    req.end()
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

function computeStats(name, concurrency, elapsedMs, latencies, okCount, errCount, statusBuckets) {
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
    statuses: statusBuckets,
  }
}

async function runScenario({ name, port, concurrency, durationMs, buildRequest, isExpectedStatus }) {
  const agent = new http.Agent({ keepAlive: true, maxSockets: concurrency })
  // Warmup a few connections before timing
  await Promise.all(
    Array.from({ length: Math.min(concurrency, 8) }, (_, idx) => sendRequest(agent, port, buildRequest(idx + 1)))
  )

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
  agent.destroy()
  return computeStats(name, concurrency, elapsedMs, latencies, okCount, errCount, statusBuckets)
}

function formatTable(rows) {
  const headers = ["Scenario", "Conc", "Reqs", "RPS", "Avg(ms)", "P50(ms)", "P95(ms)", "P99(ms)", "Err%"]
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
    console.log(`[1/4] 正在构建压测二进制与初始化隔离沙盒 (${sandboxDir})...`)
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

    const manifestPath = execFileSync(
      "go",
      [
        "run",
        "-tags",
        "nodynamic",
        "./cmd/bench-seed",
        "-dir",
        sandboxDir,
        "-contents",
        String(opts.contents),
        "-members",
        String(opts.members),
      ],
      { cwd: backendDir, encoding: "utf8" }
    ).trim()

    const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"))
    const port = await getFreePort()

    console.log(`[2/4] 启动独立 GoCMS 服务进程 http://127.0.0.1:${port} (已预置 ${manifest.content_count} 篇内容, ${manifest.members.length} 个会员)...`)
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

    const terms = manifest.search_terms
    const members = manifest.members

    console.log(`[3/4] 执行单接口并发压测 (Concurrency=${opts.concurrency}, Duration=${opts.durationMs}ms/场景)...`)
    const endpointSuites = [
      {
        name: "GET /api/health",
        buildRequest: (seq) => ({
          path: "/api/health",
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET / (Static Home)",
        buildRequest: (seq) => ({
          path: "/",
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/content (Page)",
        buildRequest: (seq) => ({
          path: `/api/content?page=${(seq % 10) + 1}&page_size=20`,
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/search?q=... (Hot)",
        buildRequest: (seq) => ({
          path: `/api/search?q=${encodeURIComponent(terms[seq % terms.length])}&page=1&page_size=20`,
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/search?q=... (Cold)",
        buildRequest: (seq) => ({
          path: `/api/search?q=DOC-${String((seq % manifest.content_count) + 1).padStart(5, "0")}&page=1&page_size=20`,
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/commerce/catalog",
        buildRequest: (seq) => ({
          path: "/api/commerce/catalog?page=1",
          headers: { "X-Forwarded-For": nextSyntheticIP(seq) },
        }),
        isExpectedStatus: (s) => s === 200,
      },
      {
        name: "GET /api/v1/me (Auth)",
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
        buildRequest: () => ({
          path: "/api/admin/stats?include_top=false",
          headers: { Cookie: manifest.admin_cookie },
        }),
        isExpectedStatus: (s) => s === 200,
      },
    ]

    const endpointResults = []
    for (const item of endpointSuites) {
      const stat = await runScenario({
        name: item.name,
        port,
        concurrency: opts.concurrency,
        durationMs: opts.durationMs,
        buildRequest: item.buildRequest,
        isExpectedStatus: item.isExpectedStatus,
      })
      endpointResults.push(stat)
    }

    console.log(`\n=== 单接口并发基准结果 (Concurrency = ${opts.concurrency}) ===`)
    console.log(formatTable(endpointResults))

    console.log(`\n[4/4] 执行混合流量阶梯并发压测 (Ramp-up: ${opts.rampLevels.join(" -> ")})...`)
    const buildMixed = (seq) => {
      const b = seq % 20
      const xff = nextSyntheticIP(seq)
      if (b < 7) {
        return { path: "/", headers: { "X-Forwarded-For": xff }, checkStatus: (s) => s === 200 }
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
        concurrency: level,
        durationMs: opts.durationMs,
        buildRequest: buildMixed,
        isExpectedStatus: (s) => s === 200,
      })
      rampResults.push(stat)
    }

    console.log(`\n=== 混合流量阶梯并发结果 (75% 公开读 / 15% 商城与会员读 / 10% 写入) ===`)
    console.log(formatTable(rampResults))

    if (opts.outFile) {
      const report = {
        generatedAt: new Date().toISOString(),
        platform: `${os.platform()}-${os.arch()}`,
        cpus: os.cpus()[0]?.model || "unknown",
        config: opts,
        endpoints: endpointResults,
        rampUp: rampResults,
      }
      fs.writeFileSync(opts.outFile, JSON.stringify(report, null, 2))
      console.log(`\n报告已导出至: ${opts.outFile}`)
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
