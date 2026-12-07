import { existsSync, readFileSync } from "node:fs"
import { resolve } from "node:path"

export const DEFAULT_CONFIG_FILE = ".deploy.local.json"

export function shellQuote(value) {
  return `'${String(value).replace(/'/g, `'\\''`)}'`
}

export function parseDeployArgs(argv) {
  const options = {
    help: false,
    dryRun: false,
  }

  const valueFlags = {
    "--target": "target",
    "--tag": "tag",
    "--source": "source",
    "--file": "file",
    "--config": "config",
    "--host": "host",
    "--user": "user",
    "--port": "port",
    "--key": "identityFile",
    "--binary": "binary",
    "--os": "os",
    "--arch": "arch",
    "--service": "service",
    "--pid-file": "pidFile",
    "--start-command": "startCommand",
    "--restart-command": "restartCommand",
    "--health-url": "healthUrl",
    "--health-timeout": "healthTimeout",
  }

  for (let index = 0; index < argv.length; index += 1) {
    const token = argv[index]
    if (token === "-h" || token === "--help") {
      options.help = true
      continue
    }
    if (token === "--dry-run") {
      options.dryRun = true
      continue
    }

    const eqIndex = token.indexOf("=")
    const flag = eqIndex >= 0 ? token.slice(0, eqIndex) : token
    const field = valueFlags[flag]
    if (!field) {
      throw new Error(`未知参数：${token}`)
    }

    let value
    if (eqIndex >= 0) {
      value = token.slice(eqIndex + 1)
    } else {
      index += 1
      if (index >= argv.length) {
        throw new Error(`参数 ${flag} 缺少值`)
      }
      value = argv[index]
    }
    options[field] = value
  }

  return options
}

export function loadDeployConfigFile(configPath) {
  if (!existsSync(configPath)) {
    return null
  }
  try {
    return JSON.parse(readFileSync(configPath, "utf8"))
  } catch (error) {
    throw new Error(`无法读取部署配置 ${configPath}：${error.message}`)
  }
}

export function resolveDeployPlan({ root, argv = [], env = process.env, configData = undefined }) {
  const cli = parseDeployArgs(argv)
  if (cli.help) {
    return { help: true }
  }

  const configPath = resolve(root, cli.config || env.DEPLOY_CONFIG || DEFAULT_CONFIG_FILE)
  const fileConfig = configData !== undefined ? configData : loadDeployConfigFile(configPath)

  let targetName = cli.target || env.DEPLOY_TARGET || fileConfig?.defaultTarget || ""
  let targetConfig = {}

  if (fileConfig && typeof fileConfig === "object") {
    const targets = fileConfig.targets
    if (targets && typeof targets === "object") {
      const names = Object.keys(targets)
      if (!targetName && names.length === 1) {
        targetName = names[0]
      }
      if (targetName) {
        if (!targets[targetName]) {
          throw new Error(`在 ${configPath} 中未找到部署目标 "${targetName}"（可用目标：${names.join(", ") || "无"}）`)
        }
        targetConfig = targets[targetName]
      }
    } else if (!targetName) {
      targetConfig = fileConfig
    }
  } else if (cli.config || env.DEPLOY_CONFIG) {
    throw new Error(`找不到指定的部署配置文件：${configPath}`)
  }

  const pick = (cliValue, envValue, fileValue, fallback = "") => {
    for (const candidate of [cliValue, envValue, fileValue]) {
      if (candidate !== undefined && candidate !== null && String(candidate).trim() !== "") {
        return String(candidate).trim()
      }
    }
    return fallback
  }

  const portRaw = pick(cli.port, env.DEPLOY_PORT, targetConfig.port, "22")
  const port = Number(portRaw)
  if (!Number.isInteger(port) || port <= 0 || port > 65535) {
    throw new Error(`SSH 端口无效：${portRaw}`)
  }

  const file = pick(cli.file, env.DEPLOY_FILE, targetConfig.file)
  const source = pick(cli.source, env.DEPLOY_SOURCE, targetConfig.source, file ? "file" : "release")
  if (!["release", "build", "file"].includes(source)) {
    throw new Error(`部署来源无效：${source}（可选 release、build、file）`)
  }
  if (source === "file" && !file) {
    throw new Error("source=file 时必须通过 --file 或 FILE 指定本地二进制或压缩包路径")
  }

  const healthTimeoutRaw = pick(cli.healthTimeout, env.DEPLOY_HEALTH_TIMEOUT, targetConfig.healthTimeout, "90")
  const healthTimeout = Number(healthTimeoutRaw)
  if (!Number.isInteger(healthTimeout) || healthTimeout <= 0 || healthTimeout > 600) {
    throw new Error(`健康检查超时时间无效：${healthTimeoutRaw}（范围 1-600 秒）`)
  }

  const plan = {
    help: false,
    dryRun: cli.dryRun || env.DEPLOY_DRY_RUN === "1" || env.DRY_RUN === "1",
    configPath,
    targetName: targetName || "default",
    source,
    tag: pick(cli.tag, env.DEPLOY_TAG, targetConfig.tag),
    file,
    host: pick(cli.host, env.DEPLOY_HOST, targetConfig.host),
    user: pick(cli.user, env.DEPLOY_USER, targetConfig.user, "root"),
    port,
    identityFile: pick(cli.identityFile, env.DEPLOY_KEY, targetConfig.identityFile),
    os: pick(cli.os, env.DEPLOY_OS, targetConfig.os, "linux"),
    arch: pick(cli.arch, env.DEPLOY_ARCH, targetConfig.arch, "amd64"),
    binary: pick(cli.binary, env.DEPLOY_BINARY, targetConfig.binary),
    service: pick(cli.service, env.DEPLOY_SERVICE, targetConfig.service),
    pidFile: pick(cli.pidFile, env.DEPLOY_PID_FILE, targetConfig.pidFile),
    startCommand: pick(cli.startCommand, env.DEPLOY_START_COMMAND, targetConfig.startCommand),
    restartCommand: pick(cli.restartCommand, env.DEPLOY_RESTART_COMMAND, targetConfig.restartCommand),
    healthUrl: pick(cli.healthUrl, env.DEPLOY_HEALTH_URL, targetConfig.healthUrl),
    healthTimeout,
  }

  if (!plan.host) {
    throw new Error(`缺少服务器地址（host），请在 ${DEFAULT_CONFIG_FILE} 中配置或通过 --host / DEPLOY_HOST 传入`)
  }
  if (!plan.binary) {
    throw new Error(`缺少远程二进制路径（binary），请在 ${DEFAULT_CONFIG_FILE} 中配置或通过 --binary / DEPLOY_BINARY 传入`)
  }
  if (!plan.service && !plan.restartCommand && !plan.startCommand) {
    throw new Error("缺少服务重启方式：请配置 service、restartCommand 或 startCommand 之一")
  }

  return plan
}

export function buildRemoteInstallScript({
  remoteUploadPath,
  isArchive,
  expectedEntry = "",
  binary,
  service = "",
  pidFile = "",
  startCommand = "",
  restartCommand = "",
  healthUrl = "",
  healthTimeout = 90,
}) {
  const lines = [
    "#!/usr/bin/env bash",
    "set -euo pipefail",
    "",
    `REMOTE_UPLOAD=${shellQuote(remoteUploadPath)}`,
    `IS_ARCHIVE=${shellQuote(isArchive ? "1" : "0")}`,
    `EXPECTED_ENTRY=${shellQuote(expectedEntry)}`,
    `REMOTE_BINARY=${shellQuote(binary)}`,
    `SERVICE_NAME=${shellQuote(service)}`,
    `PID_FILE=${shellQuote(pidFile)}`,
    `START_COMMAND=${shellQuote(startCommand)}`,
    `RESTART_COMMAND=${shellQuote(restartCommand)}`,
    `HEALTH_URL=${shellQuote(healthUrl)}`,
    `HEALTH_TIMEOUT=${shellQuote(String(healthTimeout))}`,
    "",
    'STAGE_DIR="$(mktemp -d /tmp/gocms-deploy.XXXXXX)"',
    'BINARY_DIR="$(dirname "$REMOTE_BINARY")"',
    'BINARY_NAME="$(basename "$REMOTE_BINARY")"',
    'NEW_BINARY="${BINARY_DIR}/.${BINARY_NAME}.new.$$"',
    'BACKUP_BINARY="${BINARY_DIR}/.${BINARY_NAME}.bak.$$"',
    "",
    "cleanup() {",
    '  rm -rf "$STAGE_DIR" "$REMOTE_UPLOAD" "$NEW_BINARY" "$BACKUP_BINARY"',
    "}",
    "trap cleanup EXIT",
    "",
    'if [ ! -f "$REMOTE_UPLOAD" ]; then',
    '  echo "远程安装包不存在：$REMOTE_UPLOAD" >&2',
    "  exit 1",
    "fi",
    "",
    'if [ "$IS_ARCHIVE" = "1" ]; then',
    '  EXTRACT_DIR="$STAGE_DIR/extract"',
    '  mkdir -p "$EXTRACT_DIR"',
    "  if command -v unzip >/dev/null 2>&1; then",
    '    unzip -q "$REMOTE_UPLOAD" -d "$EXTRACT_DIR"',
    "  elif command -v python3 >/dev/null 2>&1; then",
    '    python3 -m zipfile -e "$REMOTE_UPLOAD" "$EXTRACT_DIR"',
    "  else",
    '    echo "服务器缺少 unzip 或 python3，无法解压更新包" >&2',
    "    exit 1",
    "  fi",
    '  if [ -n "$EXPECTED_ENTRY" ] && [ -f "$EXTRACT_DIR/$EXPECTED_ENTRY" ]; then',
    '    STAGED_BIN="$EXTRACT_DIR/$EXPECTED_ENTRY"',
    "  else",
    '    mapfile -t FOUND_FILES < <(find "$EXTRACT_DIR" -maxdepth 2 -type f)',
    '    if [ "${#FOUND_FILES[@]}" -ne 1 ]; then',
    '      echo "压缩包内应只包含 1 个可执行文件，实际找到 ${#FOUND_FILES[@]} 个" >&2',
    "      exit 1",
    "    fi",
    '    STAGED_BIN="${FOUND_FILES[0]}"',
    "  fi",
    "else",
    '  STAGED_BIN="$REMOTE_UPLOAD"',
    "fi",
    "",
    'if [ ! -s "$STAGED_BIN" ]; then',
    '  echo "更新二进制文件为空：$STAGED_BIN" >&2',
    "  exit 1",
    "fi",
    "",
    'mkdir -p "$BINARY_DIR"',
    'cp "$STAGED_BIN" "$NEW_BINARY"',
    'if [ -f "$REMOTE_BINARY" ]; then',
    '  chown --reference="$REMOTE_BINARY" "$NEW_BINARY" 2>/dev/null || true',
    '  chmod --reference="$REMOTE_BINARY" "$NEW_BINARY" 2>/dev/null || chmod 755 "$NEW_BINARY"',
    '  cp -p "$REMOTE_BINARY" "$BACKUP_BINARY"',
    "else",
    '  chmod 755 "$NEW_BINARY"',
    "fi",
    'chmod +x "$NEW_BINARY"',
    "",
    "find_running_pids() {",
    '  local pids=()',
    '  if [ -n "$PID_FILE" ] && [ -f "$PID_FILE" ]; then',
    '    local file_pid',
    '    file_pid="$(tr -dc "0-9" < "$PID_FILE")"',
    '    if [ -n "$file_pid" ] && kill -0 "$file_pid" 2>/dev/null; then',
    '      local exe_path',
    '      exe_path="$(readlink "/proc/$file_pid/exe" 2>/dev/null || true)"',
    '      exe_path="${exe_path% (deleted)}"',
    '      if [ "$exe_path" = "$REMOTE_BINARY" ] || [ -z "$exe_path" ]; then',
    '        pids+=("$file_pid")',
    "      fi",
    "    fi",
    "  fi",
    "  for proc_exe in /proc/[0-9]*/exe; do",
    '    [ -L "$proc_exe" ] || continue',
    '    local target',
    '    target="$(readlink "$proc_exe" 2>/dev/null || true)"',
    '    target="${target% (deleted)}"',
    '    if [ "$target" = "$REMOTE_BINARY" ]; then',
    '      local proc_pid="${proc_exe#/proc/}"',
    '      proc_pid="${proc_pid%/exe}"',
    '      if [ "${#pids[@]}" -eq 0 ] || [[ ! " ${pids[*]} " =~ " ${proc_pid} " ]]; then',
    '        pids+=("$proc_pid")',
    "      fi",
    "    fi",
    "  done",
    '  if [ "${#pids[@]}" -gt 0 ]; then',
    '    printf "%s\\n" "${pids[@]}"',
    "  fi",
    "}",
    "",
    "stop_running_pids() {",
    '  local pids=()',
    '  mapfile -t pids < <(find_running_pids)',
    '  if [ "${#pids[@]}" -eq 0 ]; then',
    "    return 0",
    "  fi",
    '  echo "正在优雅停止旧进程：${pids[*]}"',
    '  for pid in "${pids[@]}"; do',
    '    kill -TERM "$pid" 2>/dev/null || true',
    "  done",
    "  for _ in $(seq 1 75); do",
    "    local alive=0",
    '    for pid in "${pids[@]}"; do',
    '      if kill -0 "$pid" 2>/dev/null; then',
    "        alive=1",
    "      fi",
    "    done",
    '    if [ "$alive" -eq 0 ]; then',
    "      return 0",
    "    fi",
    "    sleep 0.2",
    "  done",
    '  echo "旧进程未在 15 秒内退出，发送 SIGKILL..." >&2',
    '  for pid in "${pids[@]}"; do',
    '    kill -KILL "$pid" 2>/dev/null || true',
    "  done",
    "  sleep 1",
    "}",
    "",
    "start_service() {",
    '  if [ -n "$SERVICE_NAME" ]; then',
    '    systemctl restart "$SERVICE_NAME"',
    '  elif [ -n "$RESTART_COMMAND" ]; then',
    '    bash -c "$RESTART_COMMAND"',
    "  else",
    '    bash -c "$START_COMMAND"',
    "  fi",
    "}",
    "",
    "verify_service() {",
    '  if [ -n "$SERVICE_NAME" ]; then',
    "    for _ in $(seq 1 30); do",
    '      if systemctl is-active --quiet "$SERVICE_NAME"; then',
    "        break",
    "      fi",
    "      sleep 0.5",
    "    done",
    '    systemctl is-active --quiet "$SERVICE_NAME" || return 1',
    '  elif [ -n "$PID_FILE" ]; then',
    "    local started=0",
    "    for _ in $(seq 1 30); do",
    '      if [ -f "$PID_FILE" ]; then',
    '        local pid',
    '        pid="$(tr -dc "0-9" < "$PID_FILE")"',
    '        if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then',
    "          started=1",
    "          break",
    "        fi",
    "      fi",
    "      sleep 0.5",
    "    done",
    '    [ "$started" -eq 1 ] || return 1',
    "  fi",
    '  if [ -n "$HEALTH_URL" ]; then',
    "    local healthy=0",
    '    for elapsed in $(seq 1 "$HEALTH_TIMEOUT"); do',
    '      if curl -fsS --max-time 3 "$HEALTH_URL" >/dev/null 2>&1; then',
    "        healthy=1",
    "        break",
    "      fi",
    '      if [ -n "$PID_FILE" ] && [ -f "$PID_FILE" ]; then',
    '        local check_pid',
    '        check_pid="$(tr -dc "0-9" < "$PID_FILE")"',
    '        if [ -z "$check_pid" ] || ! kill -0 "$check_pid" 2>/dev/null; then',
    '          echo "新进程已提前退出（PID: ${check_pid:-unknown}）" >&2',
    "          return 1",
    "        fi",
    "      fi",
    '      if [ $((elapsed % 10)) -eq 0 ]; then',
    '        echo "等待服务就绪中... (${elapsed}s/${HEALTH_TIMEOUT}s)"',
    "      fi",
    "      sleep 1",
    "    done",
    '    [ "$healthy" -eq 1 ] || return 1',
    "  fi",
    '  if [ -n "$PID_FILE" ] && [ -f "$PID_FILE" ]; then',
    '    local final_pid',
    '    final_pid="$(tr -dc "0-9" < "$PID_FILE")"',
    '    [ -n "$final_pid" ] && kill -0 "$final_pid" 2>/dev/null || return 1',
    "  fi",
    "  return 0",
    "}",
    "",
    "rollback() {",
    '  echo "新版本启动或健康检查失败，正在自动回滚..." >&2',
    '  if [ -z "$SERVICE_NAME" ] && [ -z "$RESTART_COMMAND" ]; then',
    "    stop_running_pids || true",
    "  fi",
    '  if [ -f "$BACKUP_BINARY" ]; then',
    '    mv -f "$BACKUP_BINARY" "$REMOTE_BINARY"',
    "    start_service || true",
    "  fi",
    "  exit 1",
    "}",
    "",
    'if [ -z "$SERVICE_NAME" ] && [ -z "$RESTART_COMMAND" ]; then',
    "  stop_running_pids",
    "fi",
    "",
    'mv -f "$NEW_BINARY" "$REMOTE_BINARY"',
    'start_service || rollback',
    'verify_service || rollback',
    "",
    'echo "部署完成：$REMOTE_BINARY"',
    'ls -lh "$REMOTE_BINARY"',
    'if [ -n "$PID_FILE" ] && [ -f "$PID_FILE" ]; then',
    '  echo "当前 PID：$(tr -dc "0-9" < "$PID_FILE")"',
    "fi",
  ]
  return `${lines.join("\n")}\n`
}
