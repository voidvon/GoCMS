#!/usr/bin/env node

import { spawnSync } from "node:child_process"
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { basename, dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { buildRemoteInstallScript, DEFAULT_CONFIG_FILE, resolveDeployPlan } from "./deploy-config.mjs"

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..")

function printHelp() {
  console.log(`用法：
  make deploy [TARGET=<目标名>] [TAG=<vX.Y.Z>] [SOURCE=release|build|file] [FILE=<本地路径>] [DRY_RUN=1]
  node scripts/deploy.mjs [选项]

说明：
  面向无法直连 GitHub 的服务器，从本机下载 GitHub Release（或本地交叉编译）并通过 SSH/SCP 更新远程 GoCMS 二进制。
  不会覆盖服务器的 data/、assets/、templates/、web/ 等运行数据，启动失败时自动回滚到上一版本。

本地配置：
  在仓库根目录创建 ${DEFAULT_CONFIG_FILE}（已被 .gitignore 忽略），示例：
  {
    "defaultTarget": "prod",
    "targets": {
      "prod": {
        "host": "1.2.3.4",
        "user": "root",
        "port": 22,
        "identityFile": "/path/to/id_ed25519",
        "os": "linux",
        "arch": "amd64",
        "binary": "/opt/gocms/gocms",
        "service": "gocms",
        "healthUrl": "http://127.0.0.1:8080/admin/"
      }
    }
  }
  如果使用宝塔或脚本启动，可用 pidFile + startCommand（或 restartCommand）替代 service。

常用选项：
  --target <name>           选择配置文件中的部署目标
  --source <release|build|file>
                            更新包来源：release（默认，使用 gh 下载）、build（本地交叉编译）、file（本地文件）
  --tag <vX.Y.Z>            指定 GitHub Release 标签（默认自动获取最新 Release）
  --file <path>             指定本地二进制文件或 release zip 包路径
  --config <path>           指定配置文件路径（默认 ${DEFAULT_CONFIG_FILE}）
  --dry-run                 仅打印部署计划，不上传或重启服务
  -h, --help                显示此帮助`)
}

function fail(message) {
  console.error(`部署失败：${message}`)
  process.exit(1)
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, {
    cwd: options.cwd ?? root,
    encoding: "utf8",
    env: options.env,
    input: options.input,
    stdio: options.capture
      ? [options.input !== undefined ? "pipe" : "ignore", "pipe", "pipe"]
      : [options.input !== undefined ? "pipe" : "inherit", "inherit", "inherit"],
  })

  if (result.error) {
    fail(`${command} 不可用：${result.error.message}`)
  }
  if (result.status !== 0) {
    const detail = options.capture ? result.stderr.trim() : ""
    fail(`${command} ${args.join(" ")} 执行失败${detail ? `：${detail}` : ""}`)
  }
  return result
}

function capture(command, args, options = {}) {
  return run(command, args, { ...options, capture: true }).stdout.trim()
}

function resolveLatestReleaseTag() {
  const raw = capture("gh", ["release", "view", "--json", "tagName"])
  const parsed = JSON.parse(raw)
  if (!parsed?.tagName) {
    fail("无法获取最新的 GitHub Release 标签")
  }
  return parsed.tagName
}

function readCurrentVersion() {
  const packagePath = resolve(root, "frontend/package.json")
  const parsed = JSON.parse(readFileSync(packagePath, "utf8"))
  if (!parsed?.version) {
    fail(`无法从 ${packagePath} 读取版本号`)
  }
  return `v${parsed.version}`
}

function prepareArtifact(plan, temporaryRoot) {
  const suffix = plan.os === "windows" ? ".exe" : ""

  if (plan.source === "file") {
    const localPath = resolve(root, plan.file)
    if (!existsSync(localPath)) {
      fail(`本地文件不存在：${localPath}`)
    }
    return {
      localPath,
      isArchive: localPath.toLowerCase().endsWith(".zip"),
      expectedEntry: "",
      label: basename(localPath),
    }
  }

  if (plan.source === "release") {
    const tag = plan.tag || resolveLatestReleaseTag()
    const binaryName = `gocms-${tag}-${plan.os}-${plan.arch}${suffix}`
    const assetName = `gocms-${tag}-${plan.os}-${plan.arch}.zip`
    console.log(`正在从 GitHub Release ${tag} 下载 ${assetName}...`)
    run("gh", ["release", "download", tag, "--pattern", assetName, "--dir", temporaryRoot])
    const archivePath = join(temporaryRoot, assetName)
    if (!existsSync(archivePath)) {
      fail(`下载完成但未找到 ${assetName}`)
    }
    return {
      localPath: archivePath,
      isArchive: true,
      expectedEntry: binaryName,
      label: `${tag} (${assetName})`,
    }
  }

  const tag = plan.tag || readCurrentVersion()
  const binaryName = `gocms-${tag}-${plan.os}-${plan.arch}${suffix}`
  const binaryPath = join(temporaryRoot, binaryName)
  const archiveName = `gocms-${tag}-${plan.os}-${plan.arch}.zip`
  const archivePath = join(temporaryRoot, archiveName)

  console.log(`正在本地构建前端、购物前台与 ${plan.os}/${plan.arch} 二进制...`)
  run("npm", ["run", "build"], { cwd: resolve(root, "frontend") })
  run("npm", ["run", "build"], { cwd: resolve(root, "storefront") })
  run("node", ["scripts/sync-embedded.mjs"])
  run(
    "go",
    ["build", "-tags", "nodynamic", "-trimpath", "-ldflags", "-s -w", "-o", binaryPath, "./cmd/site"],
    {
      cwd: resolve(root, "backend"),
      env: { ...process.env, CGO_ENABLED: "0", GOOS: plan.os, GOARCH: plan.arch },
    },
  )
  run("zip", ["-9", archivePath, binaryName], { cwd: temporaryRoot })

  return {
    localPath: archivePath,
    isArchive: true,
    expectedEntry: binaryName,
    label: `local-build ${tag} (${plan.os}/${plan.arch})`,
  }
}

function buildSshBaseArgs(plan, isScp = false) {
  const args = ["-o", "BatchMode=yes", "-o", "ConnectTimeout=15"]
  if (plan.identityFile) {
    args.push("-i", plan.identityFile)
  }
  if (plan.port !== 22) {
    args.push(isScp ? "-P" : "-p", String(plan.port))
  }
  return args
}

function describeRestartMode(plan) {
  if (plan.service) return `systemd (${plan.service})`
  if (plan.restartCommand) return `restartCommand`
  return plan.pidFile ? `startCommand + pidFile (${plan.pidFile})` : `startCommand`
}

let plan
try {
  plan = resolveDeployPlan({ root, argv: process.argv.slice(2), env: process.env })
} catch (error) {
  fail(error.message)
}

if (plan.help) {
  printHelp()
  process.exit(0)
}

if (plan.identityFile && !existsSync(plan.identityFile)) {
  fail(`SSH 私钥文件不存在：${plan.identityFile}`)
}

const resolvedTag = plan.source === "release" ? plan.tag || (plan.dryRun ? "latest" : "") : plan.tag

console.log(`部署目标：${plan.targetName} (${plan.user}@${plan.host}:${plan.port})`)
console.log(`目标平台：${plan.os}/${plan.arch}`)
console.log(`远程程序：${plan.binary}`)
console.log(`更新来源：${plan.source}${resolvedTag ? ` (${resolvedTag})` : ""}${plan.file ? ` (${plan.file})` : ""}`)
console.log(`重启方式：${describeRestartMode(plan)}`)
if (plan.healthUrl) {
  console.log(`健康检查：${plan.healthUrl}（超时 ${plan.healthTimeout}s）`)
}

if (plan.dryRun) {
  console.log("试运行结束，未下载、上传或重启服务")
  process.exit(0)
}

const temporaryRoot = mkdtempSync(join(tmpdir(), "gocms-deploy-"))
try {
  const artifact = prepareArtifact(plan, temporaryRoot)
  const remoteAddress = `${plan.user}@${plan.host}`
  const stamp = `${Date.now()}-${process.pid}`
  const remoteUploadPath = `/tmp/gocms-upload-${stamp}${artifact.isArchive ? ".zip" : ""}`

  console.log(`正在上传 ${artifact.label} 到 ${remoteAddress}:${remoteUploadPath}...`)
  run("scp", [...buildSshBaseArgs(plan, true), artifact.localPath, `${remoteAddress}:${remoteUploadPath}`])

  console.log("正在远程替换二进制并重启服务...")
  const remoteScript = buildRemoteInstallScript({
    remoteUploadPath,
    isArchive: artifact.isArchive,
    expectedEntry: artifact.expectedEntry,
    binary: plan.binary,
    service: plan.service,
    pidFile: plan.pidFile,
    startCommand: plan.startCommand,
    restartCommand: plan.restartCommand,
    healthUrl: plan.healthUrl,
    healthTimeout: plan.healthTimeout,
  })
  run("ssh", [...buildSshBaseArgs(plan, false), remoteAddress, "bash", "-s"], {
    input: remoteScript,
  })
  console.log(`已完成 ${plan.targetName} 更新（${artifact.label}）`)
} finally {
  rmSync(temporaryRoot, { recursive: true, force: true })
}
