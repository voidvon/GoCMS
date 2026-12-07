/**
 * GoCMS k6 混合并发与阶梯压测脚本
 *
 * 使用步骤：
 * 1. 生成隔离沙盒（可选 -scale small|medium|large）：
 *    cd backend && go run -tags nodynamic ./cmd/bench-seed -dir /tmp/gocms-k6 -scale medium
 * 2. 启动编译好的 ./bin/site 指向该沙盒目录（端口如 18090）
 * 3. 执行 k6 压测：
 *    BASE_URL=http://127.0.0.1:18090 MANIFEST=/tmp/gocms-k6/bench-manifest.json k6 run scripts/bench/k6-scenarios.js
 */

import http from "k6/http"
import { check } from "k6"
import exec from "k6/execution"

const BASE_URL = __ENV.BASE_URL || "http://127.0.0.1:18090"
const manifest = __ENV.MANIFEST ? JSON.parse(open(__ENV.MANIFEST)) : null

export const options = {
  scenarios: {
    mixed_cms_traffic: {
      executor: "ramping-vus",
      startVUs: 5,
      stages: [
        { duration: "20s", target: 20 },
        { duration: "30s", target: 50 },
        { duration: "30s", target: 100 },
        { duration: "20s", target: 200 },
        { duration: "10s", target: 0 },
      ],
    },
  },
  thresholds: {
    http_req_failed: ["rate<0.01"],
    http_req_duration: ["p(95)<200", "p(99)<500"],
  },
}

function syntheticIP(seq) {
  const b2 = 18 + ((seq >> 16) & 1)
  const b3 = (seq >> 8) & 0xff
  const b4 = (seq & 0xfe) | 1
  return `198.${b2}.${b3}.${b4}`
}

export default function () {
  const seq = exec.scenario.iterationInTest + 1
  const xff = syntheticIP(seq)
  const bucket = seq % 20

  if (bucket < 7) {
    const res = http.get(`${BASE_URL}/`, { headers: { "X-Forwarded-For": xff } })
    check(res, { "home 200": (r) => r.status === 200 })
    return
  }

  if (bucket < 12) {
    const page = (seq % 10) + 1
    const res = http.get(`${BASE_URL}/api/content?page=${page}&page_size=20`, {
      headers: { "X-Forwarded-For": xff },
    })
    check(res, { "content list 200": (r) => r.status === 200 })
    return
  }

  if (bucket < 16) {
    const terms = manifest?.search_terms || ["alpha", "beta", "gamma"]
    const q = terms[seq % terms.length]
    const res = http.get(`${BASE_URL}/api/search?q=${encodeURIComponent(q)}&page=1&page_size=20`, {
      headers: { "X-Forwarded-For": xff },
    })
    check(res, { "search 200": (r) => r.status === 200 })
    return
  }

  if (bucket < 18) {
    const res = http.get(`${BASE_URL}/api/commerce/catalog?page=1`, {
      headers: { "X-Forwarded-For": xff },
    })
    check(res, { "catalog 200": (r) => r.status === 200 })
    return
  }

  if (bucket === 18 && manifest?.members?.length) {
    const m = manifest.members[seq % manifest.members.length]
    const res = http.get(`${BASE_URL}/api/v1/me`, {
      headers: { Cookie: m.cookie, "X-Forwarded-For": xff },
    })
    check(res, { "member profile 200": (r) => r.status === 200 })
    return
  }

  const res = http.post(
    `${BASE_URL}/api/messages`,
    {
      title: `k6 Inquiry ${seq}`,
      name: "Visitor",
      phone: "13800000000",
      content: "k6 end-to-end mixed load write check",
    },
    { headers: { "X-Forwarded-For": xff } }
  )
  check(res, { "feedback 201": (r) => r.status === 201 })
}
