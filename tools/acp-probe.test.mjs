import test from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { parseProbeReport, probeEnvironment } from "./acp-probe.mjs";

test("probe 只继承系统运行环境，将所有 Provider 数据与凭据隔离", () => {
  const root = path.resolve("owned-run");
  const source = { PATH: "/bin", HOME: "/real-home", XDG_CONFIG_HOME: "/real-config", TMPDIR: path.join(root, "tmp"), OPENAI_API_KEY: "private", GOOGLE_APPLICATION_CREDENTIALS: "/private.json", HTTP_PROXY: "http://private", AGY_SESSION: "private", SPOOL_HOME: "/real-spool" };
  const env = probeEnvironment(source, root);
  assert.equal(env.PATH, source.PATH);
  assert.equal(env.TMPDIR, source.TMPDIR);
  for (const name of ["HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA", "SPOOL_HOME"]) {
    assert.ok(env[name].startsWith(root + path.sep));
    assert.notEqual(env[name], source[name]);
  }
  for (const name of ["OPENAI_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "HTTP_PROXY", "AGY_SESSION"]) assert.equal(env[name], undefined);
  assert.equal(source.HOME, "/real-home");
  assert.throws(() => probeEnvironment(source, ""));
  assert.throws(() => probeEnvironment(source, "relative"));
});

test("probe 认证门控与无输入准备分别返回，不把未知或清理失败当成功", () => {
  const authentication = parseProbeReport('{"status":"authentication_required","error_code":-32000}');
  assert.equal(authentication.status, "authentication_required");
  assert.equal(authentication.error_code, -32000);
  const prepared = parseProbeReport('{"status":"prepared_without_prompt","state":{"connected":true}}');
  assert.equal(prepared.state.connected, true);
  for (const status of ["failed", "cleanup_unverified", "isolation_required", "ready"]) {
    assert.throws(() => parseProbeReport(JSON.stringify({ status })));
  }
  assert.throws(() => parseProbeReport("not-json"));
});
