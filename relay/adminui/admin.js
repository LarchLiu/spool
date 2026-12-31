import { locale, t } from "./presentation.js";
(() => {
  const $ = (id) => document.getElementById(id);
  const invalidToken = "管理员 token 无效，请重新输入。";
  let credential = "";
  let settings;
  let detectionTimer;
  let generation = 0;
  let pending;
  let settingsRevision = 0;
  let settingsWrite = false;
  let settingsDirty = false;
  let egressDirty = false;
  let bandwidthDirty = false;
  let bandwidthTimer;
  let bandwidthPending;
  let bandwidthRevision = 0;
  let bandwidthSnapshot;
  let bandwidthError = false;
  let issuedTokens = [];
  let batchResult = false;
  let tokenMode = "single";
  let creating = false;
  let registrations = [];
  let tokenResult = { total: 0, pages: 1, counts: {}, metrics: {} };
  const selectedRecords = new Map();
  let detailEntry;
  let listBusy = false;
  let listError = false;
  let listRevision = 0;
  let activityPage = 1;
  let activityResult = { events: [], page: 1, pages: 1, total: 0 };
  let trafficRows = [];
  let trafficRevision = 0;
  let trafficStatus = "";
  let currentPage = "servers";
  let purgeEntries = [];

  let tokenFilter = "registered";
  let tokenPage = 1;
  const tokenPageSize = 20;
  const selectedTokens = new Set();
  let pageTokens = [];
  let bulkBusy = false;
  let detailsID = "";
  let detailCopyMessage = "";
  let bulkAction;
  let revokeEntry;
  let deviceIDTrigger;
  let notice;
  const tokenTabs = [...document.querySelectorAll("[data-token-filter]")];
  const emptyStates = {
    registered:
      "暂无已注册的 token。服务器使用 token 完成首次注册后会显示在这里。",
    revoked: "暂无已撤销或已注销的 token。",
    unused: "暂无未注册的 token。生成新 token 后会显示在这里。",
    all: "暂无 token。生成第一个 token 开始使用。",
  };
  const narrowSidebar = matchMedia("(max-width: 700px)");
  function setSidebar(open, restoreFocus = false) {
    const wasOpen = $("dashboard").classList.contains("sidebar-open");
    const expanded = open && narrowSidebar.matches;
    $("dashboard").classList.toggle("sidebar-open", expanded);
    $("sidebar-toggle").setAttribute("aria-expanded", String(expanded));
    $("sidebar-backdrop").hidden = !expanded;
    $("settings-sidebar").inert = narrowSidebar.matches && !expanded;
    $("settings-main").inert = $("mobile-header").inert = expanded;
    if (narrowSidebar.matches)
      $("settings-sidebar").setAttribute("aria-hidden", String(!expanded));
    else $("settings-sidebar").removeAttribute("aria-hidden");
    if (expanded) {
      $("settings-sidebar").setAttribute("role", "dialog");
      $("settings-sidebar").setAttribute("aria-modal", "true");
      $("sidebar-close").focus();
    } else {
      $("settings-sidebar").removeAttribute("role");
      $("settings-sidebar").removeAttribute("aria-modal");
      if (wasOpen && restoreFocus && narrowSidebar.matches)
        $("sidebar-toggle").focus();
    }
  }
  $("sidebar-toggle").addEventListener("click", () => setSidebar(true));
  $("sidebar-close").addEventListener("click", () => setSidebar(false, true));
  $("sidebar-backdrop").addEventListener("click", () =>
    setSidebar(false, true),
  );
  $("settings-sidebar").addEventListener("keydown", (event) => {
    if (!$("dashboard").classList.contains("sidebar-open")) return;
    if (event.key === "Escape") {
      event.preventDefault();
      setSidebar(false, true);
    } else if (event.key === "Tab") {
      const focusable = [
        ...$("settings-sidebar").querySelectorAll("a, button"),
      ].filter((element) => !element.disabled && element.checkVisibility());
      const target = event.shiftKey ? focusable.at(-1) : focusable[0];
      if (
        document.activeElement ===
        (event.shiftKey ? focusable[0] : focusable.at(-1))
      ) {
        event.preventDefault();
        target.focus();
      }
    }
  });
  $("dashboard-preferences").addEventListener(
    "click",
    () => setSidebar(false, true),
    { capture: true },
  );
  narrowSidebar.addEventListener("change", () => setSidebar(false));
  setSidebar(false);

  const local =
    location.hostname === "localhost" ||
    location.hostname === "[::1]" ||
    /^127\.\d+\.\d+\.\d+$/.test(location.hostname);
  if (location.protocol !== "https:" && !local) {
    $("login-button").disabled = true;
    showNotice(
      "请使用 HTTPS 管理网址，或通过 SSH 将管理端口转发到本机后访问。管理员 token 需要安全的连接。",
    );
  }

  function showNotice(message, success = false, values = {}) {
    notice = { message, success, values };
    ($("dashboard").hidden ? $("login-notice") : $("dashboard-notice")).append(
      $("notice"),
    );
    $("notice").textContent = t(message, values);
    $("notice").hidden = !message;
    $("notice").className = success ? "success" : "";
  }
  function logout() {
    setSidebar(false);
    generation++;
    credential = "";
    settings = undefined;
    settingsWrite = false;
    settingsDirty = egressDirty = bandwidthDirty = false;
    clearTimeout(detectionTimer);
    clearTimeout(bandwidthTimer);
    bandwidthRevision++;
    bandwidthSnapshot = undefined;
    bandwidthError = false;
    bandwidthPending = undefined;
    $("bandwidth-form").reset();
    $("bandwidth-server-form").reset();
    $("bandwidth-policies").replaceChildren();
    $("bandwidth-known-servers").replaceChildren();
    $("bandwidth-navigation").hidden = true;
    renderBandwidthLive();
    $("admin-token").value = "";
    issuedTokens = [];
    batchResult = false;
    renderIssuedTokens();
    tokenFilter = "registered";
    tokenPage = 1;
    selectedTokens.clear();
    selectedRecords.clear();
    detailEntry = undefined;
    tokenResult = { total: 0, pages: 1, counts: {}, metrics: {} };
    listRevision++;
    listBusy = false;
    listError = false;
    activityPage = 1;
    activityResult = { events: [], page: 1, pages: 1, total: 0 };
    renderActivity();
    trafficRevision++;
    trafficRows = [];
    trafficStatus = "";
    $("traffic-date").value = "";
    renderTraffic();
    purgeEntries = [];
    $("purge-dialog").close();
    $("purge-confirmation").value = "";
    for (const id of [
      "purge-items",
      "purge-description",
      "bulk-dialog-items",
      "bulk-dialog-description",
      "revoke-description",
    ])
      $(id).textContent = "";
    bulkBusy = false;
    bulkAction = undefined;
    revokeEntry = undefined;
    detailsID = "";
    detailCopyMessage = "";
    $("token-details-name").textContent = $("detail-copy-status").textContent =
      "";
    for (const field of $("token-details").querySelectorAll(
      "dd > code, dd > a, dd[id]",
    ))
      field.textContent = "";
    $("detail-web-url").removeAttribute("href");
    resetTokenFilters();
    renderServers([]);
    $("server-name").value = "";
    $("dashboard").hidden = true;
    $("logout").hidden = true;
    $("login").hidden = false;
    navigate("servers");
    $("revoke-dialog").close();
    $("appearance-dialog").close();
    $("bulk-dialog").close();
    $("token-details").close();
    $("refresh").removeAttribute("aria-busy");
    pending = undefined;
  }
  async function api(path, options = {}) {
    const epoch = generation;
    const response = await fetch(path, {
      ...options,
      credentials: "omit",
      cache: "no-store",
      redirect: "error",
      headers: {
        Authorization: "Bearer " + credential,
        ...(options.body ? { "Content-Type": "application/json" } : {}),
        ...options.headers,
      },
    });
    if (epoch !== generation) throw new Error("操作已取消。");
    if (response.status === 401) {
      logout();
      throw new Error(invalidToken);
    }
    if (response.status === 204) return null;
    const kind = (response.headers.get("Content-Type") || "")
      .split(";", 1)[0]
      .trim()
      .toLowerCase();
    let data;
    if (
      kind === "application/json" ||
      (kind.startsWith("application/") && kind.endsWith("+json"))
    ) {
      try {
        data = await response.json();
      } catch {
        // Reverse proxies may send HTML or a truncated body even with a JSON
        // content type. Preserve the HTTP status instead of exposing a parser error.
      }
    } else {
      await response.body?.cancel();
    }
    if (epoch !== generation) throw new Error("操作已取消。");
    const values = { status: response.status, path };
    if (!response.ok) {
      if (typeof data?.error === "string" && data.error)
        throw new Error(data.error);
      throw new Error(
        t(
          response.status >= 500
            ? "Relay 管理接口暂时不可用（HTTP {status}，{path}）。请稍后重试；若持续出现，请检查 Relay 服务和反向代理。"
            : "管理接口请求失败（HTTP {status}，{path}）。请检查管理地址、代理路由和 Relay 版本。",
          values,
        ),
      );
    }
    if (!data || typeof data !== "object" || Array.isArray(data))
      throw new Error(
        t(
          "管理接口返回了无效响应（HTTP {status}，{path}），预期为 JSON。请检查管理地址和反向代理。",
          values,
        ),
      );
    return data;
  }
  // Every endpoint returns the same settings snapshot. Serialize mutations and
  // ignore earlier reads, so a delayed GET cannot undo an acknowledged write.
  async function requestSettings(path, options, onSaved) {
    if (!credential || settingsWrite) return false;
    const writing = !!options?.method;
    const epoch = generation;
    const revision = ++settingsRevision;
    const current = () => epoch === generation && revision === settingsRevision;
    clearTimeout(detectionTimer);
    if (writing) {
      settingsWrite = true;
      if (settings) renderSettings(settings);
    }
    try {
      const next = await api(path, options);
      if (!current()) return false;
      onSaved?.();
      renderSettings(next);
      return true;
    } catch (error) {
      // A 401 triggers logout in api(), but still needs to explain why.
      if (
        current() ||
        (!credential &&
          epoch + 1 === generation &&
          error.message === invalidToken)
      )
        throw error;
      return false;
    } finally {
      if (current()) {
        if (writing) {
          settingsWrite = false;
          if (settings) renderSettings(settings);
        }
        pollDetection();
      }
    }
  }
  function renderSettings(next) {
    settings = next;
    renderEgress(next);
    renderBandwidthSettings(next);
    $("trusted-proxies").disabled = $("save-settings").disabled = settingsWrite;
    $("detected-proxy").textContent =
      next.detected_proxy ||
      t(next.detected_at ? "直接 TLS 连接，无需代理 IP" : "尚无");
    $("detect").disabled = !next.public_url || next.detecting || settingsWrite;
    $("detect").textContent = t(
      next.waiting_for_proxy
        ? "等待代理…"
        : next.detecting
          ? "检测中…"
          : "检测",
    );
    $("detection-dot").className =
      "dot" +
      (next.detecting
        ? " busy"
        : next.detection_error
          ? " error"
          : next.detected_at
            ? " success"
            : "");
    $("detection-label").textContent = t(
      next.waiting_for_proxy
        ? "等待代理就绪"
        : next.detecting
          ? "正在检测"
          : next.detection_error
            ? "检测未通过"
            : next.detected_at
              ? "公网连接正常"
              : "尚未验证",
    );
    $("detection-status").textContent = next.waiting_for_proxy
      ? t("正在等待公网 HTTPS 代理就绪，就绪后会自动验证…")
      : next.detecting
        ? t("正在验证公网地址，成功后将自动保存并生效…")
        : next.detection_error
          ? t(next.detection_error)
          : next.detected_at
            ? t("检测成功 · {proxy} · {date}", {
                proxy: next.detected_proxy
                  ? t("已信任代理 {proxy}", { proxy: next.detected_proxy })
                  : t("无需配置可信代理"),
                date: date(next.detected_at),
              })
            : next.public_url
              ? t("尚未验证，点击检测重试。")
              : t(
                  "请在部署环境中设置 RELAY_PUBLIC_URL，重新部署后会自动检测。",
                );
    $("registration-mode").textContent = t(
      next.registration_required
        ? "每个 token 只授权一台 Spool 服务器。"
        : "已开启自动注册；新服务器也可凭签名身份自动注册。",
    );
    $("public-url").textContent = next.public_url || t("尚未配置");
    $("web-domain").textContent = next.web_domain || t("尚未配置");
    if (!settingsDirty) {
      $("trusted-proxies").value = (next.trusted_proxies || []).join(", ");
    }
  }
  function renderEgress(next) {
    const supported = Array.isArray(next.egress_servers);
    $("fcm-egress-section").hidden = !supported;
    if (!supported) return;
    const select = $("fcm-egress-server");
    const selected = next.fcm_egress_server || "";
    const value = egressDirty ? select.value : selected;
    select.replaceChildren();
    select.append(new Option(t("Relay 直接连接"), ""));
    for (const server of next.egress_servers) {
      const state = !server.connected
        ? "离线"
        : server.allowed
          ? "已允许出站"
          : "未允许出站或版本不支持";
      const option = new Option(
        `${server.name} · ${server.id} · ${t(state)}`,
        server.id,
      );
      option.disabled = !server.connected || !server.allowed;
      select.append(option);
    }
    if (
      value &&
      ![...select.options].some((option) => option.value === value)
    ) {
      const missing = new Option(`${t("已选服务器不可用")} · ${value}`, value);
      missing.disabled = true;
      select.append(missing);
    }
    select.value = value;
    const current = next.egress_servers.find(
      (server) => server.id === selected,
    );
    $("fcm-egress-status").textContent = t(
      next.fcm_configured === false
        ? "此 Relay 尚未配置 Firebase。可以预先保存路线；配置 Firebase 前不会发送 FCM 推送。"
        : !selected
          ? "Relay 直接访问 Google OAuth 和 FCM。"
          : current?.connected && current.allowed
            ? "通过所选服务器出站。TLS 由 Relay 与 Google 建立。"
            : "所选服务器离线或未授权，推送暂不可用。不会自动切换为直接连接。",
    );
    renderEgressID(value);
    select.disabled = settingsWrite;
    $("save-fcm-egress").disabled = settingsWrite;
  }
  function renderEgressID(value) {
    $("fcm-egress-id").hidden = !value;
    $("fcm-egress-id").querySelector("code").textContent = value;
  }
  $("fcm-egress-server").addEventListener("change", (event) => {
    egressDirty = true;
    renderEgressID(event.target.value);
  });
  $("fcm-egress-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const value = $("fcm-egress-server").value;
    try {
      if (
        await requestSettings(
          "/v1/settings",
          {
            method: "PUT",
            body: JSON.stringify({ fcm_egress_server: value }),
          },
          () => {
            egressDirty = false;
          },
        )
      )
        showNotice("设置已保存。", true);
    } catch (error) {
      showNotice(error.message);
    }
  });
  function bandwidthRate(value) {
    const format = new Intl.NumberFormat(locale(), {
      maximumFractionDigits: 2,
    });
    return value > 0 && value < 0.01
      ? `< ${format.format(0.01)} Mbps`
      : `${format.format(value || 0)} Mbps`;
  }
  function bandwidthLimit(value) {
    return value ? bandwidthRate(value) : t("不限速");
  }
  function bandwidthName(id, name) {
    const cell = node("td", "");
    cell.append(node("span", name || id, "bandwidth-server-name"));
    if (name) cell.append(node("code", id, "bandwidth-server-id"));
    return cell;
  }
  function renderBandwidthSettings(next) {
    const policy = next.bandwidth;
    $("bandwidth-navigation").hidden = !policy;
    if (!policy) {
      if (currentPage === "bandwidth") navigate("network");
      return;
    }
    if (!bandwidthDirty) {
      $("bandwidth-upload").value = policy.upload_mbps || 0;
      $("bandwidth-download").value = policy.download_mbps || 0;
      $("bandwidth-total").value = policy.total_mbps || 0;
      $("bandwidth-weight").value = policy.default_weight || 1;
    }
    for (const form of [$("bandwidth-form"), $("bandwidth-server-form")]) {
      for (const input of form.querySelectorAll("input, button"))
        input.disabled = settingsWrite;
    }
    const names = new Map(
      registrations
        .filter((entry) => entry.server_id)
        .map((entry) => [entry.server_id, entry.name]),
    );
    for (const entry of bandwidthSnapshot?.servers || [])
      names.set(entry.server_id, entry.name);
    const servers = Object.entries(policy.servers || {}).sort(([a], [b]) =>
      a.localeCompare(b),
    );
    const body = $("bandwidth-policies");
    body.replaceChildren();
    for (const [id, server] of servers) {
      const row = node("tr", "");
      row.append(bandwidthName(id, names.get(id)));
      row.append(node("td", server.weight || t("继承默认")));
      row.append(node("td", bandwidthLimit(server.upload_mbps)));
      row.append(node("td", bandwidthLimit(server.download_mbps)));
      const actions = node("td", "");
      const group = node("div", "", "bandwidth-actions");
      const edit = node("button", t("编辑"), "quiet");
      edit.type = "button";
      edit.disabled = settingsWrite;
      edit.addEventListener("click", () => {
        $("bandwidth-server-id").value = id;
        $("bandwidth-server-weight").value = server.weight || 0;
        $("bandwidth-server-upload").value = server.upload_mbps || 0;
        $("bandwidth-server-download").value = server.download_mbps || 0;
        $("bandwidth-server-id").focus();
      });
      const remove = node("button", t("恢复默认"), "quiet");
      remove.type = "button";
      remove.disabled = settingsWrite;
      remove.addEventListener("click", async () => {
        const next = {
          ...settings.bandwidth,
          servers: { ...settings.bandwidth.servers },
        };
        delete next.servers[id];
        try {
          if (await saveBandwidth(next)) showNotice("设置已保存。", true);
        } catch (error) {
          showNotice(error.message);
        }
      });
      group.append(edit, remove);
      actions.append(group);
      row.append(actions);
      body.append(row);
    }
    $("bandwidth-policy-empty").hidden = servers.length > 0;
    $("bandwidth-policy-table").hidden = !servers.length;
    const known = $("bandwidth-known-servers");
    known.replaceChildren();
    for (const id of new Set([...names.keys(), ...servers.map(([id]) => id)])) {
      known.append(new Option(names.get(id) || id, id));
    }
  }
  function saveBandwidth(policy, onSaved) {
    return requestSettings(
      "/v1/settings",
      {
        method: "PUT",
        body: JSON.stringify({ bandwidth: policy }),
      },
      onSaved,
    );
  }
  $("bandwidth-form").addEventListener("input", () => {
    bandwidthDirty = true;
  });
  $("bandwidth-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!settings?.bandwidth) return;
    const next = {
      ...settings.bandwidth,
      upload_mbps: Number($("bandwidth-upload").value),
      download_mbps: Number($("bandwidth-download").value),
      total_mbps: Number($("bandwidth-total").value),
      default_weight: Number($("bandwidth-weight").value),
    };
    try {
      if (
        await saveBandwidth(next, () => {
          bandwidthDirty = false;
        })
      )
        showNotice("设置已保存。", true);
    } catch (error) {
      showNotice(error.message);
    }
  });
  $("bandwidth-server-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!settings?.bandwidth) return;
    const id = $("bandwidth-server-id").value.trim();
    const server = {
      weight: Number($("bandwidth-server-weight").value),
      upload_mbps: Number($("bandwidth-server-upload").value),
      download_mbps: Number($("bandwidth-server-download").value),
    };
    const next = {
      ...settings.bandwidth,
      servers: { ...settings.bandwidth.servers },
    };
    if (Object.values(server).some(Boolean)) next.servers[id] = server;
    else delete next.servers[id];
    try {
      if (
        await saveBandwidth(next, () => {
          $("bandwidth-server-form").reset();
        })
      )
        showNotice("设置已保存。", true);
    } catch (error) {
      showNotice(error.message);
    }
  });
  function renderBandwidthLive() {
    const snapshot = bandwidthSnapshot;
    const body = $("bandwidth-live-rows");
    body.replaceChildren();
    $("bandwidth-summary").textContent = snapshot
      ? t(
          "上传 {upload} · 下载 {download} · 活跃服务器 {active} · 等待服务器 {waiting}",
          {
            upload: bandwidthRate(snapshot.upload_mbps),
            download: bandwidthRate(snapshot.download_mbps),
            active: snapshot.active_servers,
            waiting: snapshot.waiting_servers,
          },
        )
      : "";
    for (const server of snapshot?.servers || []) {
      const row = node("tr", "");
      row.append(bandwidthName(server.server_id, server.name));
      row.append(
        node("td", bandwidthRate(server.upload_mbps), "traffic-amount"),
      );
      row.append(
        node("td", bandwidthRate(server.download_mbps), "traffic-amount"),
      );
      row.append(
        node(
          "td",
          t(
            server.waiting_upload || server.waiting_download
              ? "等待带宽"
              : server.upload_mbps || server.download_mbps
                ? "活跃"
                : "空闲",
          ),
        ),
      );
      body.append(row);
    }
    $("bandwidth-live-table").hidden = !body.childElementCount;
    const message = bandwidthError
      ? "实时带宽暂时无法读取。"
      : snapshot && !body.childElementCount
        ? "当前没有活跃的数据隧道。"
        : !snapshot && credential
          ? "正在加载…"
          : "";
    $("bandwidth-live-status").textContent = t(message);
    $("bandwidth-live-status").hidden = !message;
  }
  async function loadBandwidth() {
    if (
      !credential ||
      !settings?.bandwidth ||
      currentPage !== "bandwidth" ||
      document.hidden
    )
      return;
    if (bandwidthPending) return bandwidthPending;
    clearTimeout(bandwidthTimer);
    const epoch = generation;
    const revision = ++bandwidthRevision;
    const current = () =>
      epoch === generation && revision === bandwidthRevision;
    const request = (async () => {
      try {
        const next = await api("/v1/bandwidth");
        if (!current()) return;
        bandwidthSnapshot = next;
        bandwidthError = false;
      } catch (error) {
        if (current()) {
          bandwidthSnapshot = undefined;
          bandwidthError = true;
        }
        if (error.message === invalidToken) showNotice(error.message);
      } finally {
        if (current()) renderBandwidthLive();
      }
    })().finally(() => {
      if (bandwidthPending === request) {
        bandwidthPending = undefined;
        pollBandwidth();
      }
    });
    bandwidthPending = request;
    return request;
  }
  function pollBandwidth() {
    clearTimeout(bandwidthTimer);
    if (
      credential &&
      settings?.bandwidth &&
      currentPage === "bandwidth" &&
      !document.hidden
    ) {
      bandwidthTimer = setTimeout(loadBandwidth, 2000);
    }
  }
  document.addEventListener("visibilitychange", () => {
    clearTimeout(bandwidthTimer);
    if (!document.hidden) loadBandwidth();
  });
  const date = (value) => new Date(value).toLocaleString(locale());
  function node(tag, text, className) {
    const element = document.createElement(tag);
    element.textContent = text;
    if (className) element.className = className;
    return element;
  }
  function hideDeviceID() {
    deviceIDTrigger?.removeAttribute("aria-describedby");
    deviceIDTrigger = undefined;
    $("device-id-tooltip").hidden = true;
    $("device-id-tooltip-value").textContent = "";
  }
  function showDeviceID(trigger, id) {
    hideDeviceID();
    deviceIDTrigger = trigger;
    const tooltip = $("device-id-tooltip");
    $("device-id-tooltip-value").textContent = id;
    trigger.setAttribute("aria-describedby", tooltip.id);
    tooltip.hidden = false;
    const badge = trigger.getBoundingClientRect();
    const rect = tooltip.getBoundingClientRect();
    const width = document.documentElement.clientWidth;
    const height = innerHeight;
    const below = badge.bottom + 8;
    const above = badge.top - rect.height - 8;
    const placeBelow = below + rect.height <= height - 12 || above < 12;
    tooltip.dataset.placement = placeBelow ? "below" : "above";
    tooltip.style.left =
      Math.max(
        12,
        Math.min(
          width - rect.width - 12,
          badge.left + (badge.width - rect.width) / 2,
        ),
      ) + "px";
    tooltip.style.top =
      Math.max(
        12,
        Math.min(height - rect.height - 12, placeBelow ? below : above),
      ) + "px";
  }
  function attachDeviceID(badge, id) {
    badge.type = "button";
    for (const event of ["pointerenter", "focus", "click"])
      badge.addEventListener(event, () => showDeviceID(badge, id));
    badge.addEventListener("pointerleave", (event) => {
      if (
        deviceIDTrigger === badge &&
        document.activeElement !== badge &&
        !$("device-id-tooltip").contains(event.relatedTarget)
      )
        hideDeviceID();
    });
    badge.addEventListener("blur", () => {
      if (
        deviceIDTrigger === badge &&
        !$("device-id-tooltip").matches(":hover")
      )
        hideDeviceID();
    });
  }
  $("device-id-tooltip").addEventListener("pointerleave", (event) => {
    if (
      deviceIDTrigger &&
      document.activeElement !== deviceIDTrigger &&
      !deviceIDTrigger.contains(event.relatedTarget)
    )
      hideDeviceID();
  });
  document.addEventListener("pointerdown", (event) => {
    if (
      deviceIDTrigger &&
      !deviceIDTrigger.contains(event.target) &&
      !$("device-id-tooltip").contains(event.target)
    )
      hideDeviceID();
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && deviceIDTrigger) {
      event.preventDefault();
      hideDeviceID();
    }
  });
  document.addEventListener("scroll", hideDeviceID, true);
  window.addEventListener("resize", hideDeviceID);
  function registrationGroup(entry) {
    if (entry.revoked_at || entry.unregistered_at) return "revoked";
    return entry.server_id ? "registered" : "unused";
  }
  function registrationState(entry) {
    return entry.revoked_at
      ? "已撤销"
      : entry.unregistered_at
        ? "已注销"
        : entry.server_id
          ? "已注册"
          : "未注册";
  }
  function webState(entry) {
    return entry.web_blocked
      ? "Web 已停用"
      : entry.web_url
        ? "Web 已发布"
        : "Web 未发布";
  }
  function hasTokenFilters() {
    return (
      $("token-search").value.trim() ||
      $("token-connection-filter").value !== "all" ||
      $("token-web-filter").value !== "all"
    );
  }
  function resetTokenFilters() {
    $("token-search").value = "";
    $("token-connection-filter").value = $("token-web-filter").value = "all";
  }
  async function loadTokens() {
    if (!credential) return;
    const epoch = generation;
    const revision = ++listRevision;
    const requestedDetail = detailsID;
    listBusy = true;
    listError = false;
    renderServers(registrations);
    try {
      const result = await api("/v1/registrations/search", {
        method: "POST",
        body: JSON.stringify({
          page: tokenPage,
          page_size: tokenPageSize,
          group: tokenFilter,
          query: $("token-search").value.trim(),
          connection: $("token-connection-filter").value,
          web: $("token-web-filter").value,
          selected: [...selectedTokens],
          detail_id: requestedDetail,
          include_traffic: true,
        }),
      });
      if (revision !== listRevision) return;
      tokenResult = result;
      tokenPage = result.page;
      const selected = new Map(
        result.selected.map((entry) => [entry.id, entry]),
      );
      selectedRecords.clear();
      for (const id of selectedTokens) {
        if (!selected.has(id)) {
          selectedTokens.delete(id);
          selectedRecords.delete(id);
        } else selectedRecords.set(id, selected.get(id));
      }
      for (const entry of result.registrations)
        selectedRecords.set(entry.id, entry);
      if (requestedDetail && requestedDetail === detailsID) {
        detailEntry = result.detail;
        if (!detailEntry) $("token-details").close();
      }
      registrations = result.registrations;
    } catch (error) {
      if (epoch === generation && revision !== listRevision) return;
      if (revision === listRevision) listError = true;
      throw error;
    } finally {
      if (revision === listRevision) {
        listBusy = false;
        renderServers(registrations);
      }
    }
  }
  function requestTokens() {
    loadTokens().catch((error) => {
      if (credential) showNotice(error.message);
    });
  }
  for (const [id, event] of [
    ["token-search", "input"],
    ["token-connection-filter", "change"],
    ["token-web-filter", "change"],
  ]) {
    $(id).addEventListener(event, () => {
      tokenPage = 1;
      selectedTokens.clear();
      selectedRecords.clear();
      requestTokens();
    });
  }
  $("clear-token-filters").addEventListener("click", () => {
    resetTokenFilters();
    tokenPage = 1;
    selectedTokens.clear();
    selectedRecords.clear();
    requestTokens();
  });
  function selectedEntries() {
    return [...selectedRecords.values()].filter((entry) =>
      selectedTokens.has(entry.id),
    );
  }
  function renderSelection() {
    const entries = selectedEntries();
    const eligible = pageTokens;
    const selectedOnPage = eligible.filter((entry) =>
      selectedTokens.has(entry.id),
    ).length;
    $("select-token-page").checked =
      eligible.length > 0 && selectedOnPage === eligible.length;
    $("select-token-page").indeterminate =
      selectedOnPage > 0 && selectedOnPage < eligible.length;
    $("select-token-page").disabled =
      bulkBusy || listBusy || eligible.length === 0;
    $("token-selection-count").textContent = t("已选 {count} 项", {
      count: entries.length,
    });
    $("token-bulk-actions").hidden = entries.length === 0;
    $("bulk-purge").disabled = $("clear-token-selection").disabled =
      bulkBusy || listBusy;
    $("bulk-revoke").disabled =
      bulkBusy ||
      listBusy ||
      !entries.some((entry) => registrationGroup(entry) !== "revoked");
    $("bulk-allow-web").disabled =
      bulkBusy ||
      listBusy ||
      !entries.some(
        (entry) =>
          registrationGroup(entry) !== "revoked" &&
          entry.server_id &&
          entry.web_blocked,
      );
    $("bulk-disable-web").disabled =
      bulkBusy ||
      listBusy ||
      !entries.some(
        (entry) =>
          registrationGroup(entry) !== "revoked" &&
          entry.server_id &&
          !entry.web_blocked,
      );
    for (const checkbox of $("servers").querySelectorAll(
      "[data-select-token]",
    )) {
      checkbox.checked = selectedTokens.has(checkbox.dataset.selectToken);
      checkbox.disabled =
        bulkBusy ||
        listBusy ||
        (selectedTokens.size >= 256 && !checkbox.checked);
    }
  }
  $("select-token-page").addEventListener("change", (event) => {
    for (const entry of pageTokens) {
      if (event.target.checked) {
        if (selectedTokens.size < 256) selectedTokens.add(entry.id);
      } else selectedTokens.delete(entry.id);
    }
    renderSelection();
  });
  $("clear-token-selection").addEventListener("click", () => {
    selectedTokens.clear();
    renderSelection();
  });
  function renderTokenDetails() {
    if (!detailsID) return;
    const entry = detailEntry;
    if (!entry) {
      $("token-details").close();
      return;
    }
    $("token-details-name").textContent = entry.name;
    $("detail-copy-status").textContent = t(detailCopyMessage);
    const values = {
      "detail-token-id": entry.id,
      "detail-device-id": entry.server_id || "—",
      "detail-device-status":
        t(registrationState(entry)) +
        (registrationGroup(entry) === "registered"
          ? " · " + t(entry.connected ? "在线" : "离线")
          : ""),
      "detail-registration-ip": entry.registration_ip || "—",
      "detail-web-status": t(webState(entry)),
      "detail-web-url": entry.web_url || "—",
      "detail-connections": String(entry.connections),
      "detail-created-at": date(entry.created_at),
      "detail-revoked-at": entry.revoked_at ? date(entry.revoked_at) : "—",
      "detail-unregistered-at": entry.unregistered_at
        ? date(entry.unregistered_at)
        : "—",
    };
    for (const [id, value] of Object.entries(values)) $(id).textContent = value;
    if (entry.web_url) $("detail-web-url").href = entry.web_url;
    else $("detail-web-url").removeAttribute("href");
    for (const button of document.querySelectorAll("[data-copy-detail]"))
      button.disabled = values[button.dataset.copyDetail] === "—";
  }
  function openTokenDetails(entry) {
    detailsID = entry.id;
    detailEntry = entry;
    detailCopyMessage = "";
    renderTokenDetails();
    $("token-details").showModal();
  }
  $("close-token-details").addEventListener("click", () =>
    $("token-details").close(),
  );
  $("token-details").addEventListener("click", (event) => {
    if (event.target !== $("token-details")) return;
    const rect = event.target.getBoundingClientRect();
    if (
      event.clientX < rect.left ||
      event.clientX > rect.right ||
      event.clientY < rect.top ||
      event.clientY > rect.bottom
    )
      event.target.close();
  });
  $("token-details").addEventListener("close", () => {
    if ($("token-details").open) return;
    const id = detailsID;
    detailsID = "";
    if (
      credential &&
      (document.activeElement === document.body ||
        $("token-details").contains(document.activeElement))
    ) {
      const row = [...$("servers").children].find(
        (row) => row.dataset.tokenId === id,
      );
      (row?.querySelector(".server-name") || $("token-panel")).focus({
        preventScroll: true,
      });
    }
  });
  for (const button of document.querySelectorAll("[data-copy-detail]"))
    button.addEventListener("click", async () => {
      const field = $(button.dataset.copyDetail);
      try {
        await navigator.clipboard.writeText(field.textContent);
        detailCopyMessage = "已复制。";
        $("detail-copy-status").textContent = t(detailCopyMessage);
      } catch {
        const range = document.createRange();
        range.selectNodeContents(field);
        getSelection().removeAllRanges();
        getSelection().addRange(range);
        detailCopyMessage = "请使用系统复制快捷键复制已选中的内容。";
        $("detail-copy-status").textContent = t(detailCopyMessage);
      }
    });
  function selectTokenFilter(filter) {
    tokenFilter = filter;
    tokenPage = 1;
    selectedTokens.clear();
    selectedRecords.clear();
    requestTokens();
  }
  function changeTokenPage(offset) {
    tokenPage += offset;
    requestTokens();
    $("token-panel").focus({ preventScroll: true });
    $("token-panel").scrollIntoView({ block: "start" });
  }
  $("token-previous-page").addEventListener("click", () => changeTokenPage(-1));
  $("token-next-page").addEventListener("click", () => changeTokenPage(1));
  function actionEntries(action) {
    return selectedEntries().filter(
      (entry) =>
        registrationGroup(entry) !== "revoked" &&
        (action === "revoke" ||
          (entry.server_id && entry.web_blocked === (action === "allow"))),
    );
  }
  function renderBulkDialog() {
    if (!bulkAction) return;
    const { action, entries } = bulkAction;
    const label =
      action === "revoke"
        ? "撤销 token"
        : action === "allow"
          ? "允许 Web"
          : "停用 Web";
    $("bulk-dialog-title").textContent = t(label);
    $("bulk-dialog-description").textContent = t(
      action === "revoke"
        ? "将撤销 {count} 个 token，并断开它们的 Relay 连接。此操作无法撤回。"
        : action === "allow"
          ? "将允许 {count} 台服务器发布 Web。服务器仍需自行开启 Web。"
          : "将停用 {count} 台服务器的 Web 访问。",
      { count: entries.length },
    );
    $("bulk-dialog-items").replaceChildren(
      ...entries.map((entry) => node("li", entry.name)),
    );
    $("confirm-bulk-action").textContent = t(label);
    $("confirm-bulk-action").className =
      action === "revoke" ? "danger" : "primary";
  }
  for (const [id, action] of [
    ["bulk-revoke", "revoke"],
    ["bulk-allow-web", "allow"],
    ["bulk-disable-web", "disable"],
  ]) {
    $(id).addEventListener("click", () => {
      if (bulkBusy) return;
      const entries = actionEntries(action);
      if (!entries.length) return;
      bulkAction = { action, entries };
      renderBulkDialog();
      $("bulk-dialog").returnValue = "cancel";
      $("bulk-dialog").showModal();
    });
  }
  $("bulk-dialog").addEventListener("cancel", () => {
    bulkAction = undefined;
  });
  $("bulk-dialog")
    .querySelector("form")
    .addEventListener("submit", (event) => {
      const operation = bulkAction;
      bulkAction = undefined;
      if (event.submitter?.value === "confirm" && operation && credential) {
        performTokenAction(
          operation.action,
          operation.entries.map((entry) => entry.id),
          true,
        );
      }
    });
  function renderPurgeDialog() {
    $("purge-description").textContent = t("将永久删除 {count} 条记录。", {
      count: purgeEntries.length,
    });
    $("purge-items").replaceChildren(
      ...purgeEntries.map((entry) => node("li", entry.name)),
    );
  }
  function openPurge(entries) {
    if (bulkBusy || listBusy || !entries.length) return;
    purgeEntries = entries;
    renderPurgeDialog();
    $("purge-confirmation").value = "";
    $("confirm-purge").disabled = true;
    $("purge-dialog").returnValue = "cancel";
    $("purge-dialog").showModal();
  }
  $("bulk-purge").addEventListener("click", () => openPurge(selectedEntries()));
  $("purge-confirmation").addEventListener("input", () => {
    $("confirm-purge").disabled = $("purge-confirmation").value !== "DELETE";
  });
  $("purge-dialog").addEventListener("cancel", () => {
    purgeEntries = [];
  });
  $("purge-dialog")
    .querySelector("form")
    .addEventListener("submit", async (event) => {
      const entries = purgeEntries;
      purgeEntries = [];
      if (
        event.submitter?.value !== "purge" ||
        $("purge-confirmation").value !== "DELETE" ||
        !credential ||
        bulkBusy
      )
        return;
      const epoch = generation;
      bulkBusy = true;
      renderServers(registrations);
      try {
        if (pending) await pending;
        if (epoch !== generation) return;
        const result = await api("/v1/registrations/purge", {
          method: "POST",
          body: JSON.stringify({ ids: entries.map((entry) => entry.id) }),
        });
        for (const entry of entries) {
          selectedTokens.delete(entry.id);
          selectedRecords.delete(entry.id);
        }
        issuedTokens = issuedTokens.filter(
          (result) =>
            !entries.some((entry) => entry.id === result.registration.id),
        );
        renderIssuedTokens();
        await refresh();
        if (epoch === generation)
          showNotice("已永久删除 {count} 条记录。", true, {
            count: result.purged,
          });
      } catch (error) {
        if (epoch === generation) showNotice(error.message);
      } finally {
        if (epoch === generation) {
          bulkBusy = false;
          renderServers(registrations);
        }
      }
    });
  function byteValue(bytes, className) {
    const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"];
    let amount = bytes;
    let unit = 0;
    while (amount >= 1024 && unit < units.length - 1) {
      amount /= 1024;
      unit++;
    }
    const value = node(
      "span",
      amount.toLocaleString(locale(), {
        maximumFractionDigits: 2,
      }) +
        " " +
        units[unit],
      className,
    );
    value.title = t("{bytes} 字节", { bytes: bytes.toLocaleString(locale()) });
    return value;
  }
  function renderTraffic() {
    const body = $("traffic-rows");
    const rows = document.createDocumentFragment();
    for (const entry of trafficRows) {
      const row = document.createElement("tr");
      const server = node("td", entry.name || "");
      server.append(
        node(
          "code",
          entry.server_id,
          entry.name ? "server-detail mono" : "mono",
        ),
      );
      row.append(server);
      for (const [label, bytes] of [
        ["上传", entry.upload_bytes],
        ["下载", entry.download_bytes],
      ]) {
        const cell = node("td", "", "traffic-amount");
        cell.dataset.label = t(label);
        cell.append(byteValue(bytes));
        row.append(cell);
      }
      rows.append(row);
    }
    body.replaceChildren(rows);
    $("traffic-table").hidden = !trafficRows.length;
    $("traffic-status").hidden = !trafficStatus;
    $("traffic-status").textContent = t(trafficStatus);
    $("traffic-report").setAttribute(
      "aria-busy",
      String(trafficStatus === "正在加载…"),
    );
  }
  async function loadTraffic() {
    if (!credential) return;
    const revision = ++trafficRevision;
    const date = $("traffic-date").value;
    trafficRows = [];
    trafficStatus = date ? "正在加载…" : "";
    renderTraffic();
    if (!date) return;
    try {
      const result = await api("/v1/traffic/search", {
        method: "POST",
        body: JSON.stringify({ date }),
      });
      if (revision !== trafficRevision) return;
      trafficRows = result.rows;
      trafficStatus = trafficRows.length ? "" : "当天暂无流量记录。";
    } catch {
      if (revision !== trafficRevision) return;
      trafficStatus = "流量数据暂时无法读取。";
    } finally {
      if (revision === trafficRevision) renderTraffic();
    }
  }
  $("traffic-date").addEventListener("change", () => {
    showNotice("");
    loadTraffic();
  });
  const activityLabels = {
    generate: "生成 token",
    rotate: "重新签发 token",
    revoke: "撤销 token",
    allow: "允许 Web",
    disable: "停用 Web",
    purge: "永久删除",
    register: "设备注册",
    auto_registered: "自动注册",
    unregister: "设备注销",
  };
  function renderActivity() {
    const { events, page, pages, total } = activityResult;
    $("activity-rows").replaceChildren(
      ...events.map((event) => {
        const row = document.createElement("tr");
        const target = node("td", event.name || "—");
        if (event.target_id)
          target.append(node("span", event.target_id, "server-detail mono"));
        const cells = [
          node("td", date(event.time)),
          node("td", t(activityLabels[event.action] || event.action)),
          target,
          node(
            "td",
            t(event.result === "success" ? "成功" : "失败"),
            event.result === "success" ? "activity-success" : "activity-failed",
          ),
        ];
        ["操作时间", "操作", "目标", "结果"].forEach(
          (label, i) => (cells[i].dataset.label = t(label)),
        );
        row.append(...cells);
        return row;
      }),
    );
    $("activity-empty").hidden = total > 0;
    $("activity-table").hidden = total === 0;
    $("activity-pagination").hidden = total === 0;
    $("activity-page-status").textContent = t("第 {page} / {pages} 页", {
      page,
      pages,
    });
    $("activity-page-summary").textContent = t(
      "第 {start}–{end} 条，共 {total} 条",
      {
        start: total ? (page - 1) * 20 + 1 : 0,
        end: Math.min(page * 20, total),
        total,
      },
    );
    $("activity-previous-page").disabled = page === 1;
    $("activity-next-page").disabled = page === pages;
  }
  let activityRevision = 0;
  async function loadActivity() {
    const revision = ++activityRevision;
    $("activity-page").setAttribute("aria-busy", "true");
    $("activity-previous-page").disabled = $("activity-next-page").disabled =
      true;
    try {
      const result = await api("/v1/activity/search", {
        method: "POST",
        body: JSON.stringify({ page: activityPage, page_size: 20 }),
      });
      if (revision !== activityRevision) return;
      activityResult = result;
    } finally {
      if (revision === activityRevision) {
        // Failed navigation keeps the page whose events are still displayed.
        activityPage = activityResult.page;
        $("activity-page").setAttribute("aria-busy", "false");
        renderActivity();
      }
    }
  }
  for (const [id, offset] of [
    ["activity-previous-page", -1],
    ["activity-next-page", 1],
  ])
    $(id).addEventListener("click", () => {
      activityPage += offset;
      loadActivity().catch((error) => {
        if (credential) showNotice(error.message);
      });
    });
  async function performTokenAction(action, ids, batch = false) {
    if (bulkBusy || !credential) return;
    const epoch = generation;
    bulkBusy = true;
    renderServers(registrations);
    const completed = [];
    const failed = [];
    try {
      if (pending) await pending;
      for (const id of ids) {
        if (epoch !== generation) return;
        try {
          await api(
            "/v1/registrations/" + encodeURIComponent(id),
            action === "revoke"
              ? { method: "DELETE" }
              : {
                  method: "PATCH",
                  body: JSON.stringify({ web_blocked: action === "disable" }),
                },
          );
          completed.push(id);
          selectedTokens.delete(id);
        } catch (error) {
          if (epoch !== generation) return;
          failed.push(id);
          selectedTokens.add(id);
        }
      }
      if (action === "revoke") {
        issuedTokens = issuedTokens.filter(
          (result) => !completed.includes(result.registration.id),
        );
        renderIssuedTokens();
      }
      await refresh();
      if (epoch !== generation) return;
      if (failed.length) {
        showNotice(
          "成功 {success} 项，失败 {failed} 项。失败项保留选择，可重试。",
          false,
          { success: completed.length, failed: failed.length },
        );
      } else if (batch) {
        showNotice("已更新 {count} 项。", true, { count: completed.length });
      } else {
        showNotice(
          action === "revoke" ? "token 已撤销。" : "Web 发布资格已更新。",
          true,
        );
      }
    } catch (error) {
      if (epoch === generation) showNotice(error.message);
    } finally {
      if (epoch === generation) {
        bulkBusy = false;
        renderServers(registrations);
      }
    }
  }
  for (const [index, tab] of tokenTabs.entries()) {
    tab.addEventListener("click", () =>
      selectTokenFilter(tab.dataset.tokenFilter),
    );
    tab.addEventListener("keydown", (event) => {
      let next;
      if (event.key === "ArrowRight") next = (index + 1) % tokenTabs.length;
      else if (event.key === "ArrowLeft")
        next = (index - 1 + tokenTabs.length) % tokenTabs.length;
      else if (event.key === "Home") next = 0;
      else if (event.key === "End") next = tokenTabs.length - 1;
      else return;
      event.preventDefault();
      selectTokenFilter(tokenTabs[next].dataset.tokenFilter);
      tokenTabs[next].focus();
    });
  }
  function renderServers(list) {
    hideDeviceID();
    registrations = list;
    const counts = tokenResult.counts;
    for (const tab of tokenTabs) {
      const selected = tab.dataset.tokenFilter === tokenFilter;
      tab.setAttribute("aria-selected", String(selected));
      tab.tabIndex = selected ? 0 : -1;
      tab.disabled = bulkBusy;
      tab.querySelector(".tab-count").textContent =
        counts[tab.dataset.tokenFilter] || 0;
    }
    $("token-panel").setAttribute(
      "aria-labelledby",
      "token-tab-" + tokenFilter,
    );
    const { total, pages } = tokenResult;
    const start = (tokenPage - 1) * tokenPageSize;
    pageTokens = list;
    $("token-panel").setAttribute("aria-busy", String(listBusy));
    const rows = pageTokens.map((entry) => {
      const row = document.createElement("tr");
      row.dataset.tokenId = entry.id;
      const identity = document.createElement("td");
      const identityRow = node("div", "", "token-identity");
      {
        const checkbox = document.createElement("input");
        checkbox.type = "checkbox";
        checkbox.dataset.selectToken = entry.id;
        checkbox.setAttribute(
          "aria-label",
          t("选择 {name}", { name: entry.name }),
        );
        checkbox.addEventListener("change", () => {
          if (checkbox.checked && selectedTokens.size < 256)
            selectedTokens.add(entry.id);
          else selectedTokens.delete(entry.id);
          renderSelection();
        });
        identityRow.append(checkbox);
      }
      const identityCopy = node("div", "", "token-identity-copy");
      const name = node("button", entry.name, "server-name");
      name.type = "button";
      name.disabled = listBusy;
      name.setAttribute("aria-haspopup", "dialog");
      name.addEventListener("click", () => openTokenDetails(entry));
      identityCopy.append(name);
      const created = node("time", "", "server-detail token-created");
      created.dateTime = entry.created_at;
      created.append(
        node(
          "span",
          t("创建于 {date}", { date: date(entry.created_at) }),
          "created-full",
        ),
        node(
          "span",
          new Date(entry.created_at).toLocaleDateString(locale()),
          "created-date",
        ),
      );
      if (entry.automatic) created.append(" · " + t("自动注册"));
      identityCopy.append(created);
      identityRow.append(identityCopy);
      identity.append(identityRow);
      const state = registrationState(entry);
      const status = node("td", "", "device-status");
      const badge = node(
        entry.server_id ? "button" : "span",
        t(state),
        "badge" +
          (registrationGroup(entry) === "revoked"
            ? " revoked"
            : registrationGroup(entry) === "unused"
              ? " unused"
              : entry.connected
                ? " online"
                : ""),
      );
      if (entry.server_id) attachDeviceID(badge, entry.server_id);
      status.append(badge);
      if (registrationGroup(entry) === "registered")
        status.append(
          node(
            "span",
            t(entry.connected ? "在线" : "离线"),
            "connection-state",
          ),
        );
      const action = document.createElement("td");
      const actions = node("div", "", "server-actions");
      action.append(actions);
      if (!entry.revoked_at && !entry.unregistered_at) {
        if (entry.server_id) {
          const webButton = node(
            "button",
            t(entry.web_blocked ? "允许 Web" : "停用 Web"),
            "quiet",
          );
          webButton.disabled = bulkBusy || listBusy;
          webButton.addEventListener("click", () =>
            performTokenAction(entry.web_blocked ? "allow" : "disable", [
              entry.id,
            ]),
          );
          actions.append(webButton);
        }
        const button = node("button", t("撤销"), "quiet revoke");
        button.disabled = bulkBusy || listBusy;
        button.addEventListener("click", () => revoke(entry));
        actions.append(button);
      }
      const purge = node("button", t("永久删除"), "quiet revoke purge");
      purge.disabled = bulkBusy || listBusy;
      purge.addEventListener("click", () => openPurge([entry]));
      actions.append(purge);
      const ip = node("td", entry.registration_ip || "—", "mono");
      const web = document.createElement("td");
      const webStatus = node("div", "", "web-status");
      if (entry.web_url) {
        const link = node("a", "", "web-link");
        link.href = entry.web_url;
        link.title = entry.web_url;
        link.setAttribute("aria-label", entry.web_url);
        link.target = "_blank";
        link.rel = "noopener noreferrer";
        const svg = document.createElementNS(
          "http://www.w3.org/2000/svg",
          "svg",
        );
        svg.setAttribute("viewBox", "0 0 24 24");
        svg.setAttribute("aria-hidden", "true");
        const circle = document.createElementNS(svg.namespaceURI, "circle");
        circle.setAttribute("cx", "12");
        circle.setAttribute("cy", "12");
        circle.setAttribute("r", "10");
        const path = document.createElementNS(svg.namespaceURI, "path");
        path.setAttribute(
          "d",
          "M2 12h20M12 2a18 18 0 0 1 0 20 18 18 0 0 1 0-20",
        );
        svg.append(circle, path);
        link.append(svg);
        webStatus.append(link);
      } else {
        const unavailable = node("span", "—", "muted");
        unavailable.title = t("Web 未发布");
        webStatus.append(unavailable);
      }
      const connections = node(
        "span",
        String(entry.connections),
        "connection-count",
      );
      connections.title = t("当前连接");
      webStatus.append(connections);
      web.append(webStatus);
      status.dataset.label = t("设备状态");
      ip.dataset.label = t("注册 IP");
      web.dataset.label = t("Web 状态");
      action.dataset.label = t("操作");
      const daily = node("td", "", "token-traffic");
      daily.dataset.label = t("今日流量（UTC）");
      if (tokenResult.traffic_date) daily.title = tokenResult.traffic_date;
      const totals = tokenResult.traffic?.[entry.server_id];
      if (totals) {
        for (const [label, bytes] of [
          ["上传", totals.upload_bytes],
          ["下载", totals.download_bytes],
        ]) {
          const line = document.createElement("div");
          line.append(node("span", t(label), "muted"), byteValue(bytes));
          daily.append(line);
        }
      } else {
        daily.textContent = "—";
        if (entry.server_id) daily.title = t("流量数据暂时无法读取。");
      }
      row.append(identity, status, ip, web, daily, action);
      return row;
    });
    $("servers").replaceChildren(...rows);
    $("empty-state").textContent = t(
      hasTokenFilters()
        ? "没有匹配的 token，请调整搜索或筛选条件。"
        : emptyStates[tokenFilter],
    );
    $("token-list-status").textContent = t(
      listBusy
        ? "正在加载…"
        : listError
          ? "列表加载失败，请点击刷新重试。"
          : "",
    );
    $("token-list-status").hidden = !listBusy && !listError;
    $("empty-state").hidden = total > 0 || listError || listBusy;
    $("token-table").hidden = total === 0 || listError;
    $("token-pagination").hidden = total === 0 || listError;
    $("token-page-summary").textContent = t(
      "第 {start}–{end} 条，共 {total} 条",
      {
        start: total ? start + 1 : 0,
        end: Math.min(start + tokenPageSize, total),
        total: total,
      },
    );
    $("token-page-status").textContent = t("第 {page} / {pages} 页", {
      page: tokenPage,
      pages,
    });
    $("token-previous-page").disabled = bulkBusy || listBusy || tokenPage === 1;
    $("token-next-page").disabled = bulkBusy || listBusy || tokenPage === pages;
    for (const id of [
      "token-search",
      "token-connection-filter",
      "token-web-filter",
    ])
      $(id).disabled = bulkBusy;
    $("clear-token-filters").disabled = bulkBusy || !hasTokenFilters();
    $("refresh").disabled = bulkBusy || !!pending;
    renderSelection();
    renderTokenDetails();
    $("online-count").textContent = tokenResult.metrics.online || 0;
    $("active-count").textContent = tokenResult.metrics.active || 0;
    $("connection-count").textContent = tokenResult.metrics.connections || 0;
  }
  function refresh() {
    if (!credential) return Promise.resolve();
    if (pending) return pending;
    const request = Promise.all([
      requestSettings("/v1/settings"),
      loadTokens(),
      currentPage === "activity" ? loadActivity() : null,
      currentPage === "traffic" ? loadTraffic() : null,
      currentPage === "bandwidth" ? loadBandwidth() : null,
    ]).finally(() => {
      if (pending === request) {
        pending = undefined;
        $("refresh").disabled = bulkBusy;
        $("refresh").removeAttribute("aria-busy");
      }
    });
    pending = request;
    $("refresh").disabled = true;
    $("refresh").setAttribute("aria-busy", "true");
    return request;
  }
  function navigate(page) {
    if (page === "bandwidth" && !settings?.bandwidth) page = "network";
    hideDeviceID();
    currentPage = page;
    clearTimeout(bandwidthTimer);
    bandwidthRevision++;
    if (page === "bandwidth") {
      if (settings) renderBandwidthSettings(settings);
      renderBandwidthLive();
      loadBandwidth();
    }
    const pages = {
      servers: ["服务器授权", "管理 token 的生成、注册状态与访问权限。"],
      network: ["公网连接", "查看 Relay 的公网入口与代理连接状态。"],
      bandwidth: ["带宽管理", "设置全局预算，让活跃服务器动态共享空闲带宽。"],
      traffic: ["流量统计", "按服务器查看每日上传和下载总量。"],
      activity: ["操作记录", "查看 token 和 Web 权限的变更记录。"],
    };
    for (const id of Object.keys(pages)) $(id + "-page").hidden = id !== page;
    const [title, description] = pages[page];
    $("page-title").textContent = t(title);
    $("page-description").textContent = t(description);
    for (const button of document.querySelectorAll("[data-page]")) {
      const selected = button.dataset.page === page;
      button.classList.toggle("selected", selected);
      if (selected) button.setAttribute("aria-current", "page");
      else button.removeAttribute("aria-current");
    }
    $("settings-main").scrollTo(0, 0);
  }
  for (const button of document.querySelectorAll("[data-page]")) {
    button.addEventListener("click", () => {
      navigate(button.dataset.page);
      if (button.dataset.page === "activity")
        loadActivity().catch((error) => showNotice(error.message));
      if (button.dataset.page === "traffic") {
        $("traffic-date").value ||=
          tokenResult.traffic_date || new Date().toISOString().slice(0, 10);
        loadTraffic();
      }
      setSidebar(false, true);
    });
  }
  function pollDetection() {
    clearTimeout(detectionTimer);
    if (!credential || !settings?.detecting || settingsWrite) return;
    detectionTimer = setTimeout(async () => {
      try {
        await requestSettings("/v1/settings");
      } catch (error) {
        showNotice(error.message);
      }
    }, 800);
  }
  function saveSettings() {
    return requestSettings(
      "/v1/settings",
      {
        method: "PUT",
        body: JSON.stringify({
          browser_origin: location.origin,
          trusted_proxies: $("trusted-proxies")
            .value.split(",")
            .map((v) => v.trim())
            .filter(Boolean),
        }),
      },
      () => {
        settingsDirty = false;
      },
    );
  }
  $("login-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    credential = $("admin-token").value.trim();
    $("admin-token").value = "";
    $("login-button").disabled = true;
    showNotice("");
    try {
      const epoch = generation;
      await refresh();
      if (epoch !== generation || !settings) return;
      $("login").hidden = true;
      $("dashboard").hidden = false;
      $("logout").hidden = false;
      // Remember the management origin for tenant isolation. Its listener can
      // differ from the public Relay entry, so it never supplies the probe URL.
      if (
        location.protocol === "https:" &&
        settings.admin_origin !== location.origin
      )
        await requestSettings("/v1/settings", {
          method: "PUT",
          body: JSON.stringify({ browser_origin: location.origin }),
        });
    } catch (error) {
      showNotice(error.message);
    } finally {
      $("login-button").disabled = location.protocol !== "https:" && !local;
    }
  });
  $("logout").addEventListener("click", () => {
    logout();
    showNotice("");
  });
  $("refresh").addEventListener("click", async () => {
    try {
      await refresh();
      showNotice("");
    } catch (error) {
      showNotice(error.message);
    }
  });
  $("settings-form").addEventListener("input", () => {
    settingsDirty = true;
  });
  $("settings-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    try {
      if (await saveSettings()) showNotice("设置已保存。", true);
    } catch (error) {
      showNotice(error.message);
    }
  });
  $("detect").addEventListener("click", async () => {
    try {
      if (await requestSettings("/v1/proxy-detection", { method: "POST" }))
        showNotice("");
    } catch (error) {
      showNotice(error.message);
    }
  });
  $("create-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (creating) return;
    const batch = tokenMode === "batch";
    const count = Number($("batch-count").value);
    if (batch && (!Number.isInteger(count) || count < 1 || count > 100)) {
      showNotice("count must be an integer between 1 and 100");
      return;
    }
    creating = true;
    $("create-token").disabled = true;
    renderTokenMode();
    try {
      const result = await api(
        batch ? "/v1/registrations/batch" : "/v1/registrations",
        {
          method: "POST",
          body: JSON.stringify(
            batch ? { count } : { name: $("server-name").value.trim() },
          ),
        },
      );
      issuedTokens.push(...(batch ? result.registrations : [result]));
      batchResult = batch;
      renderIssuedTokens();
      $("server-name").value = "";
      showNotice("");
      resetTokenFilters();
      selectTokenFilter("unused");
      await refresh();
    } catch (error) {
      showNotice(error.message);
    } finally {
      creating = false;
      $("create-token").disabled = false;
      renderTokenMode();
    }
  });
  $("dismiss-token").addEventListener("click", () => {
    issuedTokens = [];
    batchResult = false;
    renderIssuedTokens();
  });
  function renderTokenMode() {
    const batch = tokenMode === "batch";
    $("server-name").hidden = $("single-name-label").hidden = batch;
    $("batch-count").hidden = $("batch-count-label").hidden = !batch;
    $("batch-count").disabled = !batch || creating;
    $("server-name").disabled = batch || creating;
    $("create-token").textContent = t(
      creating ? "生成中…" : batch ? "批量生成 token" : "生成 token",
    );
    for (const button of document.querySelectorAll("[data-token-mode]")) {
      button.setAttribute(
        "aria-pressed",
        String(button.dataset.tokenMode === tokenMode),
      );
      button.disabled = creating;
    }
  }
  for (const button of document.querySelectorAll("[data-token-mode]"))
    button.addEventListener("click", () => {
      tokenMode = button.dataset.tokenMode;
      renderTokenMode();
    });
  function renderIssuedTokens() {
    $("token-result").hidden = issuedTokens.length === 0;
    $("token-result-title").textContent = t("本页生成：{count} 个 token", {
      count: issuedTokens.length,
    });
    const summary = batchResult;
    $("token-result-hint").textContent = t(
      summary
        ? "请导出 TXT 查看名称和 token。关闭页面后无法再次导出。"
        : "请及时复制或导出。本次生成的 token 仅保留在当前页面，关闭后无法再次查看。",
    );
    $("issued-results").replaceChildren(
      ...(summary ? [] : issuedTokens.slice(-1)).map((result, index) => {
        const row = node("div", "", "issued-row");
        const name = node(
          "label",
          result.registration.name,
          "issued-name mono",
        );
        const input = document.createElement("input");
        input.id = index === 0 ? "issued-token" : "issued-token-" + index;
        name.htmlFor = input.id;
        input.readOnly = true;
        input.spellcheck = false;
        input.value = result.token;
        const copy = node("button", t("复制"), "quiet");
        copy.type = "button";
        copy.addEventListener("click", async () => {
          try {
            await navigator.clipboard.writeText(input.value);
            showNotice("token 已复制。", true);
          } catch {
            input.focus();
            input.select();
            showNotice("请使用系统复制快捷键复制已选中的 token。");
          }
        });
        const control = node("div", "", "copy-row");
        control.append(input, copy);
        row.append(name, control);
        return row;
      }),
    );
  }
  $("export-tokens").addEventListener("click", () => {
    if (!issuedTokens.length) return;
    const content =
      issuedTokens
        .map(({ registration, token }) => registration.name + "\t" + token)
        .join("\r\n") + "\r\n";
    const url = URL.createObjectURL(
      new Blob([content], { type: "text/plain;charset=utf-8" }),
    );
    const link = document.createElement("a");
    link.href = url;
    link.download = "spool-relay-tokens.txt";
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  });
  function renderRevokeDialog() {
    if (revokeEntry)
      $("revoke-description").textContent = t("即将撤销 token「{name}」。", {
        name: revokeEntry.name,
      });
  }
  function revoke(entry) {
    const dialog = $("revoke-dialog");
    revokeEntry = entry;
    renderRevokeDialog();
    dialog.returnValue = "cancel";
    dialog.showModal();
  }
  $("revoke-dialog").addEventListener("cancel", () => {
    revokeEntry = undefined;
  });
  $("revoke-dialog")
    .querySelector("form")
    .addEventListener("submit", (event) => {
      const entry = revokeEntry;
      revokeEntry = undefined;
      if (event.submitter?.value === "revoke" && entry && credential)
        performTokenAction("revoke", [entry.id]);
    });
  document.addEventListener("relay-presentation-change", () => {
    if (settings) renderSettings(settings);
    if (credential) renderServers(registrations);
    renderBulkDialog();
    renderRevokeDialog();
    if (purgeEntries.length) renderPurgeDialog();
    if (notice) showNotice(notice.message, notice.success, notice.values);
    navigate(currentPage);
    renderActivity();
    renderTraffic();
    renderIssuedTokens();
    renderTokenMode();
  });
  navigate("servers");
  renderServers([]);
  renderTokenMode();
})();
