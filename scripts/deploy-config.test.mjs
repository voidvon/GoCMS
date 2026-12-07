import assert from "node:assert/strict"
import test from "node:test"
import { buildRemoteInstallScript, parseDeployArgs, resolveDeployPlan, shellQuote } from "./deploy-config.mjs"

test("parseDeployArgs parses flags with space and equals syntax", () => {
  const parsed = parseDeployArgs([
    "--target",
    "id",
    "--tag=v0.3.2",
    "--source",
    "release",
    "--dry-run",
  ])
  assert.deepEqual(parsed, {
    help: false,
    dryRun: true,
    target: "id",
    tag: "v0.3.2",
    source: "release",
  })
})

test("resolveDeployPlan merges config target, env vars, and CLI overrides", () => {
  const configData = {
    defaultTarget: "prod",
    targets: {
      prod: {
        host: "198.51.100.10",
        user: "deploy",
        port: 2222,
        identityFile: "/keys/prod",
        binary: "/opt/gocms/gocms",
        service: "gocms",
        healthUrl: "http://127.0.0.1:8080/admin/",
      },
    },
  }

  const plan = resolveDeployPlan({
    root: "/repo",
    argv: ["--tag", "v0.3.2", "--dry-run"],
    env: { DEPLOY_PORT: "2200" },
    configData,
  })

  assert.equal(plan.targetName, "prod")
  assert.equal(plan.host, "198.51.100.10")
  assert.equal(plan.user, "deploy")
  assert.equal(plan.port, 2200)
  assert.equal(plan.tag, "v0.3.2")
  assert.equal(plan.source, "release")
  assert.equal(plan.dryRun, true)
  assert.equal(plan.service, "gocms")
  assert.equal(plan.healthTimeout, 90)
})

test("resolveDeployPlan defaults source to file when --file is specified", () => {
  const plan = resolveDeployPlan({
    root: "/repo",
    argv: [
      "--host",
      "198.51.100.20",
      "--binary",
      "/opt/gocms/gocms",
      "--service",
      "gocms",
      "--file",
      "bin/site",
    ],
    env: {},
    configData: null,
  })

  assert.equal(plan.source, "file")
  assert.equal(plan.file, "bin/site")
  assert.equal(plan.user, "root")
  assert.equal(plan.port, 22)
})

test("resolveDeployPlan rejects missing required fields and invalid ports", () => {
  assert.throws(
    () => resolveDeployPlan({ root: "/repo", argv: ["--host", "198.51.100.1"], env: {}, configData: null }),
    /缺少远程二进制路径/,
  )
  assert.throws(
    () =>
      resolveDeployPlan({
        root: "/repo",
        argv: ["--host", "198.51.100.1", "--binary", "/opt/gocms/gocms"],
        env: {},
        configData: null,
      }),
    /缺少服务重启方式/,
  )
  assert.throws(
    () =>
      resolveDeployPlan({
        root: "/repo",
        argv: ["--host", "198.51.100.1", "--binary", "/opt/gocms/gocms", "--service", "gocms", "--port", "99999"],
        env: {},
        configData: null,
      }),
    /SSH 端口无效/,
  )
})

test("buildRemoteInstallScript safely quotes values and includes rollback logic", () => {
  assert.equal(shellQuote("a'b"), `'a'\\''b'`)

  const script = buildRemoteInstallScript({
    remoteUploadPath: "/tmp/gocms-upload.zip",
    isArchive: true,
    expectedEntry: "gocms-v0.3.2-linux-amd64",
    binary: "/www/wwwroot/example.com/gocms",
    pidFile: "/var/tmp/gopids/example.pid",
    startCommand: "su -s /bin/bash www -c '/opt/start.sh </dev/null >/dev/null 2>&1'",
    healthUrl: "http://127.0.0.1:1244/admin/",
  })

  assert.match(script, /set -euo pipefail/)
  assert.match(script, /IS_ARCHIVE='1'/)
  assert.match(script, /EXPECTED_ENTRY='gocms-v0\.3\.2-linux-amd64'/)
  assert.match(script, /START_COMMAND='su -s \/bin\/bash www -c '\\''\/opt\/start\.sh <\/dev\/null >\/dev\/null 2>&1'\\'''/)
  assert.match(script, /rollback\(\)/)
  assert.match(script, /verify_service \|\| rollback/)
  assert.match(script, /rm -rf "\$STAGE_DIR" "\$REMOTE_UPLOAD" "\$NEW_BINARY" "\$BACKUP_BINARY"/)
})
