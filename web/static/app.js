(function () {
  "use strict";

  const state = {
    chartMetric: "duration", // duration | size
    globalFilter: {
      device_type: "all",
      category: "",
      date_from: "",
      date_to: "",
    },
    detailFilter: {
      scene_name: "",
      keyword: "",
      sort_by: "work_date",
      sort_order: "desc",
      page: 1,
      page_size: 20,
    },
    selectedIds: new Set(),
    currentPageItems: [],
    totalPages: 1,
    dashboardData: null,
    browserState: {
      currentPath: "",
      parentPath: "",
      suggestedCategory: "",
    },
    pendingDeleteIds: [],
    lastScanRunning: false,
    toastTimer: null,
    scanPaths: [],
    browserEntries: [],
    browserPickedPaths: [],
  };

  // ==================== 主题切换（遵循 Modern Web Guidance dark-mode-toggle） ====================
  function initThemeToggle() {
    const meta = document.querySelector('meta[name="color-scheme"]');
    const btn = document.getElementById("btnThemeToggle");
    const media = window.matchMedia("(prefers-color-scheme: dark)");

    function currentRenderedTheme() {
      const val = meta.content;
      if (val === "dark" || val === "light") return val;
      return media.matches ? "dark" : "light";
    }

    function applyScheme(scheme) {
      meta.content = scheme || "light dark";
    }

    btn.addEventListener("click", () => {
      const target = currentRenderedTheme() === "dark" ? "light" : "dark";
      const systemTheme = media.matches ? "dark" : "light";
      try {
        if (target === systemTheme) {
          localStorage.removeItem("color-scheme");
          applyScheme("light dark");
        } else {
          localStorage.setItem("color-scheme", target);
          applyScheme(target);
        }
      } catch (e) {
        applyScheme(target === systemTheme ? "light dark" : target);
      }
    });

    window.addEventListener("storage", (e) => {
      if (e.key === "color-scheme") {
        applyScheme(e.newValue || "light dark");
      }
    });
  }

  // ==================== 原生 <dialog> light-dismiss 兜底与 returnValue 清理 ====================
  function initDialogs() {
    const dialogs = document.querySelectorAll("dialog");
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      const isOutside = (e, dialog) => {
        const r = dialog.getBoundingClientRect();
        return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
      };
      dialogs.forEach((dialog) => {
        if (dialog.getAttribute("closedby") !== "any") return;
        let pressedOutside = false;
        dialog.addEventListener("pointerdown", (e) => {
          pressedOutside = isOutside(e, dialog);
        });
        dialog.addEventListener("pointerup", (e) => {
          if (pressedOutside && isOutside(e, dialog)) {
            dialog.close();
          }
        });
      });
    }

    dialogs.forEach((dialog) => {
      dialog.addEventListener("close", () => {
        const val = dialog.returnValue;
        dialog.returnValue = "";
        if (dialog.id === "categoryDialog" && val === "confirm") {
          submitBatchCategory();
        } else if (dialog.id === "deleteConfirmDialog" && val === "delete") {
          submitBatchDelete();
        }
      });
    });
  }

  // ==================== 格式化工具 ====================
  function formatDuration(sec) {
    const total = Math.max(0, Math.round(Number(sec) || 0));
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    const pad = (n) => String(n).padStart(2, "0");
    if (h > 0) return `${h}h ${pad(m)}m ${pad(s)}s`;
    if (m > 0) return `${m}m ${pad(s)}s`;
    return `${s}s`;
  }

  function formatHours(sec) {
    const hours = (Number(sec) || 0) / 3600;
    if (hours >= 10) return `${hours.toFixed(1)} 小时`;
    if (hours >= 1) return `${hours.toFixed(2)} 小时`;
    return `${((Number(sec) || 0) / 60).toFixed(1)} 分钟`;
  }

  function formatBytes(bytes) {
    const val = Number(bytes) || 0;
    if (val === 0) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB", "PB"];
    const i = Math.min(units.length - 1, Math.floor(Math.log(val) / Math.log(1024)));
    const num = val / Math.pow(1024, i);
    return `${num >= 100 ? num.toFixed(0) : num >= 10 ? num.toFixed(1) : num.toFixed(2)} ${units[i]}`;
  }

  function formatDateDisplay(d) {
    if (!d || d.length !== 8) return d || "-";
    return `${d.slice(0, 4)}-${d.slice(4, 6)}-${d.slice(6, 8)}`;
  }

  function formatTimeShort(iso) {
    if (!iso) return "-";
    const dt = new Date(iso);
    if (Number.isNaN(dt.getTime())) return iso;
    return dt.toLocaleString("zh-CN", { hour12: false });
  }

  function showToast(msg) {
    const el = document.getElementById("toastBanner");
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(state.toastTimer);
    state.toastTimer = setTimeout(() => {
      el.hidden = true;
    }, 3200);
  }

  async function apiFetch(url, options) {
    const res = await fetch(url, options);
    const contentType = res.headers.get("content-type") || "";
    let data = null;
    if (contentType.includes("application/json")) {
      data = await res.json();
    }
    if (!res.ok) {
      throw new Error((data && data.error) || `请求失败 (${res.status})`);
    }
    return data;
  }

  // ==================== 多文件夹待扫描列表与磁盘目录浏览器 ====================
  const dirDialog = document.getElementById("dirBrowserDialog");

  function normalizePathKey(p) {
    return (p || "").trim().replace(/[\\/]+$/, "").toLowerCase();
  }

  function addUniquePathTo(list, rawPath) {
    const clean = (rawPath || "").trim();
    if (!clean) return false;
    const key = normalizePathKey(clean);
    if (list.some((it) => normalizePathKey(it) === key)) {
      return false;
    }
    list.push(clean);
    return true;
  }

  function renderScanPathsList() {
    const box = document.getElementById("selectedPathsBox");
    const list = document.getElementById("selectedPathsList");
    const title = document.getElementById("selectedPathsTitle");
    list.replaceChildren();

    if (state.scanPaths.length === 0) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    title.textContent = `已选 ${state.scanPaths.length} 个待扫描文件夹：`;

    state.scanPaths.forEach((p, idx) => {
      const li = document.createElement("li");
      li.className = "path-tag";
      const span = document.createElement("span");
      span.className = "mono";
      span.title = p;
      span.textContent = p;
      const rmBtn = document.createElement("button");
      rmBtn.type = "button";
      rmBtn.setAttribute("aria-label", `移除 ${p}`);
      rmBtn.textContent = "×";
      rmBtn.addEventListener("click", () => {
        state.scanPaths.splice(idx, 1);
        renderScanPathsList();
      });
      li.append(span, rmBtn);
      list.appendChild(li);
    });
  }

  function renderBrowserPickedList() {
    const box = document.getElementById("browserPickedBox");
    const list = document.getElementById("browserPickedList");
    const title = document.getElementById("browserPickedTitle");
    const confirmBtn = document.getElementById("btnSelectCurrentDir");
    list.replaceChildren();

    const count = state.browserPickedPaths.length;
    confirmBtn.textContent = count > 0 ? `确认添加（${count}）` : "选定当前目录";

    if (count === 0) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    title.textContent = `已勾选 ${count} 个目录：`;

    state.browserPickedPaths.forEach((p, idx) => {
      const li = document.createElement("li");
      li.className = "path-tag";
      const span = document.createElement("span");
      span.className = "mono";
      span.title = p;
      span.textContent = p;
      const rmBtn = document.createElement("button");
      rmBtn.type = "button";
      rmBtn.setAttribute("aria-label", `取消勾选 ${p}`);
      rmBtn.textContent = "×";
      rmBtn.addEventListener("click", () => {
        state.browserPickedPaths.splice(idx, 1);
        renderDirList(state.browserEntries);
        renderBrowserPickedList();
        syncToggleCurrentBtn();
      });
      li.append(span, rmBtn);
      list.appendChild(li);
    });
  }

  function syncToggleCurrentBtn() {
    const btn = document.getElementById("btnToggleCurrentDir");
    const cur = state.browserState.currentPath;
    if (!cur) {
      btn.disabled = true;
      btn.textContent = "勾选当前目录";
      return;
    }
    btn.disabled = false;
    const key = normalizePathKey(cur);
    const exists = state.browserPickedPaths.some((p) => normalizePathKey(p) === key);
    btn.textContent = exists ? "取消当前目录" : "勾选当前目录";
  }

  async function loadBrowseDir(path) {
    const url = path ? `/api/fs/browse?path=${encodeURIComponent(path)}` : "/api/fs/browse";
    try {
      const data = await apiFetch(url);
      state.browserState.currentPath = data.current_path || "";
      state.browserState.parentPath = data.parent_path || "";
      state.browserState.suggestedCategory = data.suggested_category || "";
      state.browserEntries = data.entries || [];

      document.getElementById("browserCurrentPath").value = data.current_path || "请选择盘符";
      document.getElementById("btnDirUp").disabled = !data.current_path;
      document.getElementById("btnSelectAllSubDirs").disabled = state.browserEntries.length === 0;
      document.getElementById("btnSelectCurrentDir").disabled = !data.current_path && state.browserPickedPaths.length === 0;
      document.getElementById("browserHint").textContent = data.suggested_category
        ? `识别到建议分类：${data.suggested_category}`
        : "";

      renderDriveBar(data.drives || [], data.current_path || "");
      renderDirList(state.browserEntries);
      renderBrowserPickedList();
      syncToggleCurrentBtn();
    } catch (err) {
      showToast(err.message);
    }
  }

  function renderDriveBar(drives, currentPath) {
    const bar = document.getElementById("driveBar");
    bar.replaceChildren();
    drives.forEach((drv) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "drive-btn";
      if (currentPath.toUpperCase().startsWith(drv.toUpperCase())) {
        btn.classList.add("active");
      }
      btn.textContent = drv;
      btn.addEventListener("click", () => loadBrowseDir(drv));
      bar.appendChild(btn);
    });
  }

  function renderDirList(entries) {
    const list = document.getElementById("dirList");
    list.replaceChildren();
    if (entries.length === 0) {
      const li = document.createElement("li");
      li.className = "dir-item";
      const emptyBtn = document.createElement("button");
      emptyBtn.type = "button";
      emptyBtn.disabled = true;
      emptyBtn.textContent = "（此目录下无子文件夹）";
      li.appendChild(emptyBtn);
      list.appendChild(li);
      return;
    }

    entries.forEach((entry) => {
      const li = document.createElement("li");
      li.className = "dir-item";

      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.setAttribute("aria-label", `勾选文件夹 ${entry.name}`);
      const key = normalizePathKey(entry.path);
      cb.checked = state.browserPickedPaths.some((p) => normalizePathKey(p) === key);
      cb.addEventListener("change", () => {
        if (cb.checked) {
          addUniquePathTo(state.browserPickedPaths, entry.path);
        } else {
          state.browserPickedPaths = state.browserPickedPaths.filter((p) => normalizePathKey(p) !== key);
        }
        renderBrowserPickedList();
        document.getElementById("btnSelectCurrentDir").disabled =
          !state.browserState.currentPath && state.browserPickedPaths.length === 0;
      });

      const btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = `📁 ${entry.name}`;
      btn.addEventListener("click", () => loadBrowseDir(entry.path));

      li.append(cb, btn);
      list.appendChild(li);
    });
  }

  function initBrowserEvents() {
    document.getElementById("btnOpenBrowser").addEventListener("click", () => {
      const initial = document.getElementById("scanPathInput").value.trim() || state.scanPaths[state.scanPaths.length - 1] || "";
      state.browserPickedPaths = [];
      dirDialog.showModal();
      loadBrowseDir(initial);
    });
    document.getElementById("btnCloseDirDialog").addEventListener("click", () => dirDialog.close());
    document.getElementById("btnCancelDirDialog").addEventListener("click", () => dirDialog.close());
    document.getElementById("btnDirUp").addEventListener("click", () => {
      loadBrowseDir(state.browserState.parentPath);
    });

    document.getElementById("btnToggleCurrentDir").addEventListener("click", () => {
      const cur = state.browserState.currentPath;
      if (!cur) return;
      const key = normalizePathKey(cur);
      const exists = state.browserPickedPaths.some((p) => normalizePathKey(p) === key);
      if (exists) {
        state.browserPickedPaths = state.browserPickedPaths.filter((p) => normalizePathKey(p) !== key);
      } else {
        addUniquePathTo(state.browserPickedPaths, cur);
      }
      renderBrowserPickedList();
      syncToggleCurrentBtn();
    });

    document.getElementById("btnSelectAllSubDirs").addEventListener("click", () => {
      state.browserEntries.forEach((entry) => addUniquePathTo(state.browserPickedPaths, entry.path));
      renderDirList(state.browserEntries);
      renderBrowserPickedList();
      document.getElementById("btnSelectCurrentDir").disabled =
        !state.browserState.currentPath && state.browserPickedPaths.length === 0;
    });

    document.getElementById("btnClearPickedDirs").addEventListener("click", () => {
      state.browserPickedPaths = [];
      renderDirList(state.browserEntries);
      renderBrowserPickedList();
      syncToggleCurrentBtn();
    });

    document.getElementById("btnSelectCurrentDir").addEventListener("click", () => {
      const picked = state.browserPickedPaths.length > 0
        ? state.browserPickedPaths
        : (state.browserState.currentPath ? [state.browserState.currentPath] : []);

      let added = 0;
      picked.forEach((p) => {
        if (addUniquePathTo(state.scanPaths, p)) added++;
      });
      renderScanPathsList();

      const catInput = document.getElementById("scanCategoryInput");
      if (!catInput.value.trim() && state.browserState.suggestedCategory) {
        catInput.value = state.browserState.suggestedCategory;
      }
      if (added > 0) {
        showToast(`已添加 ${added} 个待扫描文件夹`);
      }
      dirDialog.close();
    });
  }

  // ==================== 扫描控制与 SSE 进度 ====================
  function initScanControls() {
    document.querySelectorAll(".chip-row .chip:not(.modal-cat-chip)").forEach((chip) => {
      chip.addEventListener("click", () => {
        document.getElementById("scanCategoryInput").value = chip.dataset.cat || "";
      });
    });

    document.getElementById("btnAddScanPath").addEventListener("click", () => {
      const input = document.getElementById("scanPathInput");
      const val = input.value.trim();
      if (!val) {
        showToast("请先输入目录路径");
        return;
      }
      if (addUniquePathTo(state.scanPaths, val)) {
        renderScanPathsList();
        input.value = "";
      } else {
        showToast("该目录已在待扫描列表中");
      }
    });

    document.getElementById("btnClearScanPaths").addEventListener("click", () => {
      state.scanPaths = [];
      renderScanPathsList();
    });

    document.getElementById("scanForm").addEventListener("submit", async (e) => {
      e.preventDefault();
      const inputPath = document.getElementById("scanPathInput").value.trim();
      const category = document.getElementById("scanCategoryInput").value.trim();
      const forceUpdate = document.getElementById("forceUpdateCheck").checked;

      const pathsToScan = [...state.scanPaths];
      if (inputPath) {
        addUniquePathTo(pathsToScan, inputPath);
      }
      if (pathsToScan.length === 0) {
        showToast("请输入或至少选择一个要扫描的文件夹");
        return;
      }

      try {
        await apiFetch("/api/scan/start", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ paths: pathsToScan, category, force_update: forceUpdate }),
        });
        showToast(`已启动扫描任务（共 ${pathsToScan.length} 个文件夹）`);
      } catch (err) {
        showToast(err.message);
      }
    });

    document.getElementById("btnCancelScan").addEventListener("click", async () => {
      try {
        await apiFetch("/api/scan/cancel", { method: "POST" });
        showToast("已发送取消请求");
      } catch (err) {
        showToast(err.message);
      }
    });
  }

  function applyScanProgress(prog) {
    const pill = document.getElementById("scanStatusPill");
    const box = document.getElementById("scanProgressBox");
    const btnStart = document.getElementById("btnStartScan");
    const btnCancel = document.getElementById("btnCancelScan");
    const bar = document.getElementById("scanProgressBar");

    const statusLabelMap = {
      idle: "就绪",
      running: "扫描中",
      completed: "已完成",
      cancelled: "已取消",
      failed: "失败",
    };

    pill.dataset.status = prog.status || "idle";
    pill.textContent = statusLabelMap[prog.status] || prog.status;
    btnStart.disabled = !!prog.running;
    btnCancel.hidden = !prog.running;

    if (prog.status && prog.status !== "idle") {
      box.hidden = false;
      document.getElementById("progressMessage").textContent = prog.message || "";
      const elapsedSec = prog.elapsed_ms ? ` · 耗时 ${(prog.elapsed_ms / 1000).toFixed(2)}s` : "";
      document.getElementById("progressStats").textContent =
        `发现 ${prog.total_found} · 新增 ${prog.added_count} · 跳过 ${prog.skipped_count} · 更新 ${prog.updated_count} · 失败 ${prog.failed_count}${elapsedSec}`;
      document.getElementById("progressCurrentDir").textContent = prog.current_dir ? `当前：${prog.current_dir}` : "";
      if (prog.running) {
        bar.removeAttribute("value");
      } else {
        bar.value = 100;
      }
    }

    if (state.lastScanRunning && !prog.running) {
      loadDashboardAndSessions();
      loadScanLogs();
    }
    state.lastScanRunning = !!prog.running;
  }

  function connectScanEvents() {
    if (!("EventSource" in window)) return;
    const es = new EventSource("/api/scan/events");
    es.onmessage = (e) => {
      try {
        const prog = JSON.parse(e.data);
        applyScanProgress(prog);
      } catch (err) {}
    };
    es.onerror = () => {
      es.close();
      setTimeout(connectScanEvents, 4000);
    };
  }

  // ==================== 看板聚合数据与图表 ====================
  function buildGlobalQuery() {
    const p = new URLSearchParams();
    if (state.globalFilter.device_type && state.globalFilter.device_type !== "all") {
      p.set("device_type", state.globalFilter.device_type);
    }
    if (state.globalFilter.category) p.set("category", state.globalFilter.category);
    if (state.globalFilter.date_from) p.set("date_from", state.globalFilter.date_from);
    if (state.globalFilter.date_to) p.set("date_to", state.globalFilter.date_to);
    return p;
  }

  async function loadDashboard() {
    const params = buildGlobalQuery();
    try {
      const data = await apiFetch(`/api/stats/dashboard?${params.toString()}`);
      state.dashboardData = data;
      renderFilterOptions(data.categories || [], data.all_scenes || []);
      renderKPI(data.overview, data.categories || []);
      renderCharts(data);
      renderSummaryTables(data);
    } catch (err) {
      showToast(`加载统计失败：${err.message}`);
    }
  }

  function renderFilterOptions(categories, scenes) {
    const catSelect = document.getElementById("globalCategoryFilter");
    const prevCat = catSelect.value;
    catSelect.replaceChildren();
    catSelect.add(new Option("全部分类", ""));
    catSelect.add(new Option("未分类", "__EMPTY__"));
    categories.forEach((c) => catSelect.add(new Option(c, c)));
    if (prevCat && [...catSelect.options].some((o) => o.value === prevCat)) {
      catSelect.value = prevCat;
    }

    const sceneSelect = document.getElementById("detailSceneFilter");
    const prevScene = state.detailFilter.scene_name;
    sceneSelect.replaceChildren();
    sceneSelect.add(new Option("全部场景", ""));
    scenes.forEach((s) => sceneSelect.add(new Option(s, s)));
    if (prevScene && [...sceneSelect.options].some((o) => o.value === prevScene)) {
      sceneSelect.value = prevScene;
    } else {
      state.detailFilter.scene_name = "";
    }
  }

  function renderKPI(ov, categories) {
    document.getElementById("kpiTotalSessions").textContent = String(ov.total_sessions || 0);
    document.getElementById("kpiDeviceSplit").textContent =
      `有奥比 ${ov.orbbec_count || 0} · 无奥比 ${ov.non_orbbec_count || 0}`;
    document.getElementById("kpiTotalDuration").textContent = formatHours(ov.total_duration_sec);
    document.getElementById("kpiDurationDetail").textContent = formatDuration(ov.total_duration_sec);
    document.getElementById("kpiTotalSize").textContent = formatBytes(ov.total_size_bytes);
    document.getElementById("kpiVideoSizeSub").textContent = `纯视频 ${formatBytes(ov.total_video_size_bytes)}`;
    document.getElementById("kpiSceneCount").textContent = String(ov.scene_count || 0);
    document.getElementById("kpiCategoryCountSub").textContent = `已归类 ${categories.length} 类`;

    const share = ov.total_duration_sec > 0
      ? ((ov.orbbec_duration / ov.total_duration_sec) * 100).toFixed(1)
      : "0.0";
    document.getElementById("kpiOrbbecShare").textContent = `${share}%`;
    document.getElementById("kpiOrbbecDurationSub").textContent =
      `有奥比 ${formatDuration(ov.orbbec_duration)} / 无奥比 ${formatDuration(ov.non_orbbec_duration)}`;
  }

  function renderCharts(data) {
    renderSceneBarChart(data.by_scene || []);
    renderDeviceDonutChart(data.overview);
    renderDateTrendChart(data.by_date || []);
  }

  function createSVGElement(tag, attrs) {
    const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
    Object.entries(attrs || {}).forEach(([k, v]) => el.setAttribute(k, String(v)));
    return el;
  }

  function renderSceneBarChart(items) {
    const container = document.getElementById("sceneChartContainer");
    container.replaceChildren();
    if (!items.length) {
      const empty = document.createElement("div");
      empty.className = "chart-empty";
      empty.textContent = "暂无场景统计数据，请先选择磁盘路径扫描";
      container.appendChild(empty);
      return;
    }

    const topItems = items.slice(0, 10);
    const metric = state.chartMetric;
    const values = topItems.map((it) => (metric === "size" ? it.total_size_bytes : it.total_duration_sec));
    const maxVal = Math.max(...values, 1);

    const rowH = 34;
    const width = 760;
    const leftPad = 210;
    const rightPad = 120;
    const barMaxW = width - leftPad - rightPad;
    const height = topItems.length * rowH + 20;

    const svg = createSVGElement("svg", {
      viewBox: `0 0 ${width} ${height}`,
      width: "100%",
      height: height,
      role: "img",
      "aria-label": "场景工作量排行柱状图",
    });

    topItems.forEach((item, idx) => {
      const val = values[idx];
      const barW = Math.max(4, (val / maxVal) * barMaxW);
      const y = idx * rowH + 10;

      const labelText = item.name.length > 15 ? `${item.name.slice(0, 14)}…` : item.name;
      const text = createSVGElement("text", {
        x: leftPad - 10,
        y: y + 17,
        "text-anchor": "end",
        fill: "currentColor",
        "font-size": "12",
      });
      text.textContent = labelText;

      const track = createSVGElement("rect", {
        x: leftPad,
        y: y + 4,
        width: barMaxW,
        height: 18,
        rx: 4,
        fill: "var(--surface-muted)",
      });

      const bar = createSVGElement("rect", {
        x: leftPad,
        y: y + 4,
        width: barW,
        height: 18,
        rx: 4,
        fill: "var(--accent)",
        style: "cursor:pointer",
      });
      const titleEl = createSVGElement("title");
      titleEl.textContent = `${item.name}：${formatDuration(item.total_duration_sec)} / ${formatBytes(item.total_size_bytes)}（${item.session_count} 次）`;
      bar.appendChild(titleEl);

      bar.addEventListener("click", () => {
        filterByScene(item.name);
      });

      const valText = createSVGElement("text", {
        x: leftPad + barMaxW + 10,
        y: y + 17,
        fill: "var(--text-muted)",
        "font-size": "12",
      });
      valText.textContent = metric === "size"
        ? formatBytes(item.total_size_bytes)
        : formatDuration(item.total_duration_sec);

      svg.append(track, bar, text, valText);
    });

    container.appendChild(svg);
  }

  function renderDeviceDonutChart(ov) {
    const container = document.getElementById("deviceChartContainer");
    container.replaceChildren();
    const totalDur = Number(ov.total_duration_sec) || 0;
    const totalCnt = Number(ov.total_sessions) || 0;
    if (totalCnt === 0) {
      const empty = document.createElement("div");
      empty.className = "chart-empty";
      empty.textContent = "暂无设备分布数据";
      container.appendChild(empty);
      return;
    }

    const base = totalDur > 0 ? totalDur : totalCnt;
    const orbbecVal = totalDur > 0 ? ov.orbbec_duration : ov.orbbec_count;
    const ratio = Math.min(1, Math.max(0, orbbecVal / base));
    const r = 56;
    const c = 2 * Math.PI * r;
    const orbbecDash = ratio * c;

    const svg = createSVGElement("svg", {
      viewBox: "0 0 320 210",
      width: "100%",
      height: 210,
      role: "img",
      "aria-label": "有奥比与无奥比设备对比环形图",
    });

    const bgRing = createSVGElement("circle", {
      cx: 90,
      cy: 105,
      r,
      fill: "none",
      stroke: "var(--non-orbbec)",
      "stroke-width": 22,
    });
    const fgRing = createSVGElement("circle", {
      cx: 90,
      cy: 105,
      r,
      fill: "none",
      stroke: "var(--orbbec)",
      "stroke-width": 22,
      "stroke-dasharray": `${orbbecDash} ${c}`,
      transform: "rotate(-90 90 105)",
    });

    const centerPct = createSVGElement("text", {
      x: 90,
      y: 102,
      "text-anchor": "middle",
      fill: "currentColor",
      "font-size": "18",
      "font-weight": "700",
    });
    centerPct.textContent = `${(ratio * 100).toFixed(1)}%`;

    const centerSub = createSVGElement("text", {
      x: 90,
      y: 120,
      "text-anchor": "middle",
      fill: "var(--text-muted)",
      "font-size": "11",
    });
    centerSub.textContent = "有奥比时长占比";

    svg.append(bgRing, fgRing, centerPct, centerSub);

    const legends = [
      {
        y: 66,
        color: "var(--orbbec)",
        title: `有奥比设备：${ov.orbbec_count} 次`,
        sub: `${formatDuration(ov.orbbec_duration)} · ${formatBytes(ov.orbbec_size_bytes)}`,
      },
      {
        y: 122,
        color: "var(--non-orbbec)",
        title: `无奥比设备：${ov.non_orbbec_count} 次`,
        sub: `${formatDuration(ov.non_orbbec_duration)} · ${formatBytes(ov.non_orbbec_size_bytes)}`,
      },
    ];

    legends.forEach((lg) => {
      const dot = createSVGElement("rect", {
        x: 168,
        y: lg.y,
        width: 12,
        height: 12,
        rx: 3,
        fill: lg.color,
      });
      const t1 = createSVGElement("text", {
        x: 186,
        y: lg.y + 11,
        fill: "currentColor",
        "font-size": "12",
        "font-weight": "600",
      });
      t1.textContent = lg.title;
      const t2 = createSVGElement("text", {
        x: 186,
        y: lg.y + 28,
        fill: "var(--text-muted)",
        "font-size": "11",
      });
      t2.textContent = lg.sub;
      svg.append(dot, t1, t2);
    });

    container.appendChild(svg);
  }

  function renderDateTrendChart(items) {
    const container = document.getElementById("dateChartContainer");
    container.replaceChildren();
    if (!items.length) {
      const empty = document.createElement("div");
      empty.className = "chart-empty";
      empty.textContent = "暂无日期趋势数据";
      container.appendChild(empty);
      return;
    }

    const maxDur = Math.max(...items.map((it) => it.total_duration_sec), 1);
    const barGap = 14;
    const barW = 36;
    const leftPad = 56;
    const rightPad = 24;
    const topPad = 24;
    const plotH = 140;
    const width = Math.max(720, leftPad + rightPad + items.length * (barW + barGap));
    const height = topPad + plotH + 46;

    const svg = createSVGElement("svg", {
      viewBox: `0 0 ${width} ${height}`,
      width: "100%",
      height: height,
      role: "img",
      "aria-label": "按日期采集时长趋势柱状图",
    });

    const axis = createSVGElement("line", {
      x1: leftPad,
      y1: topPad + plotH,
      x2: width - rightPad,
      y2: topPad + plotH,
      stroke: "var(--border)",
    });
    svg.appendChild(axis);

    items.forEach((it, i) => {
      const x = leftPad + i * (barW + barGap) + 8;
      const h = Math.max(4, (it.total_duration_sec / maxDur) * plotH);
      const y = topPad + plotH - h;

      const rect = createSVGElement("rect", {
        x,
        y,
        width: barW,
        height: h,
        rx: 4,
        fill: "var(--accent)",
      });
      const tip = createSVGElement("title");
      tip.textContent = `${formatDateDisplay(it.work_date)}：${it.session_count} 次，${formatDuration(it.total_duration_sec)}，${formatBytes(it.total_size_bytes)}`;
      rect.appendChild(tip);

      const cntTxt = createSVGElement("text", {
        x: x + barW / 2,
        y: y - 6,
        "text-anchor": "middle",
        fill: "var(--text-muted)",
        "font-size": "11",
      });
      cntTxt.textContent = `${it.session_count}次`;

      const dateTxt = createSVGElement("text", {
        x: x + barW / 2,
        y: topPad + plotH + 18,
        "text-anchor": "middle",
        fill: "var(--text-muted)",
        "font-size": "11",
      });
      dateTxt.textContent = it.work_date.length === 8 ? `${it.work_date.slice(4, 6)}-${it.work_date.slice(6, 8)}` : it.work_date;

      svg.append(rect, cntTxt, dateTxt);
    });

    container.appendChild(svg);
  }

  // ==================== 多维汇总 Tab 与表格 ====================
  function initSummaryTabs() {
    const tablist = document.getElementById("summaryTablist");
    const tabs = [...tablist.querySelectorAll('[role="tab"]')];

    function activateTab(selected) {
      tabs.forEach((tab) => {
        const isTarget = tab === selected;
        tab.setAttribute("aria-selected", isTarget ? "true" : "false");
        const panel = document.getElementById(tab.dataset.panel);
        if (panel) panel.hidden = !isTarget;
      });
    }

    tabs.forEach((tab, idx) => {
      tab.addEventListener("click", () => activateTab(tab));
      tab.addEventListener("keydown", (e) => {
        if (e.key === "ArrowRight") {
          e.preventDefault();
          const next = tabs[(idx + 1) % tabs.length];
          next.focus();
          activateTab(next);
        } else if (e.key === "ArrowLeft") {
          e.preventDefault();
          const prev = tabs[(idx - 1 + tabs.length) % tabs.length];
          prev.focus();
          activateTab(prev);
        }
      });
    });
  }

  function renderSummaryTables(data) {
    renderGroupedSummaryTable("tbodySceneSummary", data.by_scene || [], "scene");
    renderGroupedSummaryTable("tbodyCategorySummary", data.by_category || [], "category");
    renderGroupedSummaryTable("tbodyTaskSummary", data.by_raw_task || [], "task");
    renderPersonSummaryTable(data.by_person || []);
  }

  function renderGroupedSummaryTable(tbodyId, rows, mode) {
    const tbody = document.getElementById(tbodyId);
    tbody.replaceChildren();
    if (!rows.length) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = mode === "scene" ? 8 : 7;
      td.textContent = "暂无统计数据";
      td.style.textAlign = "center";
      td.style.color = "var(--text-muted)";
      tr.appendChild(td);
      tbody.appendChild(tr);
      return;
    }

    rows.forEach((r) => {
      const tr = document.createElement("tr");

      const tdName = document.createElement("td");
      tdName.textContent = r.name;
      tr.appendChild(tdName);

      if (mode === "scene" || mode === "task") {
        const tdCat = document.createElement("td");
        const badge = document.createElement("span");
        badge.className = r.category ? "badge badge-cat" : "badge badge-muted";
        badge.textContent = r.category || "未分类";
        tdCat.appendChild(badge);
        tr.appendChild(tdCat);
      }

      const tdCnt = document.createElement("td");
      tdCnt.className = "num";
      tdCnt.textContent = String(r.session_count);
      tr.appendChild(tdCnt);

      const tdDev = document.createElement("td");
      tdDev.className = "num";
      tdDev.textContent = `${r.orbbec_count} / ${r.non_orbbec_count}`;
      tr.appendChild(tdDev);

      const tdDur = document.createElement("td");
      tdDur.className = "num";
      tdDur.textContent = formatDuration(r.total_duration_sec);
      tr.appendChild(tdDur);

      const tdSize = document.createElement("td");
      tdSize.className = "num";
      tdSize.textContent = formatBytes(r.total_size_bytes);
      tr.appendChild(tdSize);

      const tdVid = document.createElement("td");
      tdVid.className = "num";
      tdVid.textContent = formatBytes(r.total_video_size_bytes);
      tr.appendChild(tdVid);

      if (mode === "scene" || mode === "category") {
        const tdOp = document.createElement("td");
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-secondary btn-sm";
        btn.textContent = "查看明细";
        btn.addEventListener("click", () => {
          if (mode === "scene") {
            filterByScene(r.name);
          } else {
            const catVal = r.name === "未分类" ? "__EMPTY__" : r.name;
            document.getElementById("globalCategoryFilter").value = catVal;
            state.globalFilter.category = catVal;
            state.detailFilter.page = 1;
            loadDashboardAndSessions();
          }
        });
        tdOp.appendChild(btn);
        tr.appendChild(tdOp);
      }

      tbody.appendChild(tr);
    });
  }

  function renderPersonSummaryTable(rows) {
    const tbody = document.getElementById("tbodyPersonSummary");
    tbody.replaceChildren();
    if (!rows.length) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = 6;
      td.textContent = "暂无人员统计数据";
      td.style.textAlign = "center";
      td.style.color = "var(--text-muted)";
      tr.appendChild(td);
      tbody.appendChild(tr);
      return;
    }

    rows.forEach((r) => {
      const tr = document.createElement("tr");
      const cells = [
        { text: r.person_name || "-" },
        { text: r.height_cm > 0 ? String(r.height_cm) : "-", cls: "num" },
        { text: String(r.session_count), cls: "num" },
        { text: formatDuration(r.total_duration_sec), cls: "num" },
        { text: formatBytes(r.total_size_bytes), cls: "num" },
      ];
      cells.forEach((c) => {
        const td = document.createElement("td");
        if (c.cls) td.className = c.cls;
        td.textContent = c.text;
        tr.appendChild(td);
      });

      const tdOp = document.createElement("td");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn btn-secondary btn-sm";
      btn.textContent = "筛选此人";
      btn.addEventListener("click", () => {
        document.getElementById("detailKeywordInput").value = r.person_name;
        state.detailFilter.keyword = r.person_name;
        state.detailFilter.page = 1;
        loadSessions();
        document.getElementById("sessions-heading").scrollIntoView({ behavior: "smooth" });
      });
      tdOp.appendChild(btn);
      tr.appendChild(tdOp);
      tbody.appendChild(tr);
    });
  }

  function filterByScene(sceneName) {
    state.detailFilter.scene_name = sceneName;
    state.detailFilter.page = 1;
    document.getElementById("detailSceneFilter").value = sceneName;
    loadSessions();
    document.getElementById("sessions-heading").scrollIntoView({ behavior: "smooth" });
  }

  // ==================== 明细表格查询、排序、批量管理 ====================
  function buildDetailQuery() {
    const p = buildGlobalQuery();
    if (state.detailFilter.scene_name) p.set("scene_name", state.detailFilter.scene_name);
    if (state.detailFilter.keyword) p.set("keyword", state.detailFilter.keyword);
    p.set("sort_by", state.detailFilter.sort_by);
    p.set("sort_order", state.detailFilter.sort_order);
    p.set("page", String(state.detailFilter.page));
    p.set("page_size", String(state.detailFilter.page_size));
    return p;
  }

  async function loadSessions() {
    const params = buildDetailQuery();
    try {
      const data = await apiFetch(`/api/sessions?${params.toString()}`);
      state.currentPageItems = data.items || [];
      state.totalPages = Math.max(1, Math.ceil((data.total || 0) / state.detailFilter.page_size));
      renderSessionsTable(data);
    } catch (err) {
      showToast(`加载明细失败：${err.message}`);
    }
  }

  function renderSessionsTable(data) {
    document.getElementById("sessionsFilterSummary").textContent =
      `共 ${data.total} 条有效工作 · 累计时长 ${formatDuration(data.total_duration_sec)} · 总大小 ${formatBytes(data.total_size_bytes)}（纯视频 ${formatBytes(data.total_video_size_bytes)}）`;

    document.getElementById("paginationInfo").textContent = `第 ${data.page} / ${state.totalPages} 页`;
    document.getElementById("btnPrevPage").disabled = data.page <= 1;
    document.getElementById("btnNextPage").disabled = data.page >= state.totalPages;

    const tbody = document.getElementById("tbodySessions");
    tbody.replaceChildren();

    if (!data.items || data.items.length === 0) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = 11;
      td.textContent = "没有符合筛选条件的工作记录";
      td.style.textAlign = "center";
      td.style.color = "var(--text-muted)";
      tr.appendChild(td);
      tbody.appendChild(tr);
      updateSelectionUI();
      return;
    }

    data.items.forEach((item) => {
      const tr = document.createElement("tr");

      // 复选框
      const tdCheck = document.createElement("td");
      tdCheck.className = "col-check";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = state.selectedIds.has(item.id);
      cb.setAttribute("aria-label", `选择 ${item.session_name}`);
      cb.addEventListener("change", () => {
        if (cb.checked) state.selectedIds.add(item.id);
        else state.selectedIds.delete(item.id);
        updateSelectionUI();
      });
      tdCheck.appendChild(cb);
      tr.appendChild(tdCheck);

      // 日期
      const tdDate = document.createElement("td");
      tdDate.className = "mono";
      tdDate.textContent = formatDateDisplay(item.work_date);
      tr.appendChild(tdDate);

      // 场景分类
      const tdCat = document.createElement("td");
      const catBadge = document.createElement("span");
      catBadge.className = item.category ? "badge badge-cat" : "badge badge-muted";
      catBadge.textContent = item.category || "未分类";
      tdCat.appendChild(catBadge);
      tr.appendChild(tdCat);

      // 归一化场景
      const tdScene = document.createElement("td");
      tdScene.textContent = item.scene_name;
      tr.appendChild(tdScene);

      // 原始任务名
      const tdRaw = document.createElement("td");
      tdRaw.className = "cell-ellipsis";
      tdRaw.title = item.raw_task_name;
      tdRaw.textContent = item.raw_task_name;
      tr.appendChild(tdRaw);

      // 人员/身高/序号
      const tdPerson = document.createElement("td");
      tdPerson.title = item.dir_path;
      tdPerson.textContent = item.height_cm > 0
        ? `${item.person_name} · ${item.height_cm}cm · #${item.seq_no}`
        : item.session_name;
      tr.appendChild(tdPerson);

      // 设备类型
      const tdDev = document.createElement("td");
      const devBadge = document.createElement("span");
      devBadge.className = item.has_orbbec ? "badge badge-orbbec" : "badge badge-non-orbbec";
      devBadge.textContent = item.has_orbbec ? "有奥比" : "无奥比";
      tdDev.appendChild(devBadge);
      tr.appendChild(tdDev);

      // 时长
      const tdDur = document.createElement("td");
      tdDur.className = "num";
      tdDur.title = item.base_video_path;
      tdDur.textContent = formatDuration(item.duration_sec);
      tr.appendChild(tdDur);

      // 累计大小
      const tdTotal = document.createElement("td");
      tdTotal.className = "num";
      tdTotal.title = `共 ${item.file_count} 个文件`;
      tdTotal.textContent = formatBytes(item.total_size_bytes);
      tr.appendChild(tdTotal);

      // 纯视频大小
      const tdVid = document.createElement("td");
      tdVid.className = "num";
      tdVid.title = `共 ${item.video_count} 个视频`;
      tdVid.textContent = formatBytes(item.video_size_bytes);
      tr.appendChild(tdVid);

      // 操作
      const tdOp = document.createElement("td");
      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "btn btn-danger-outline btn-sm";
      delBtn.textContent = "删除";
      delBtn.addEventListener("click", () => {
        openDeleteDialog([item.id]);
      });
      tdOp.appendChild(delBtn);
      tr.appendChild(tdOp);

      tbody.appendChild(tr);
    });

    updateSelectionUI();
  }

  function updateSelectionUI() {
    const count = state.selectedIds.size;
    document.getElementById("selectedCountCat").textContent = String(count);
    document.getElementById("selectedCountDel").textContent = String(count);
    document.getElementById("btnBatchCategory").disabled = count === 0;
    document.getElementById("btnBatchDelete").disabled = count === 0;

    const checkAll = document.getElementById("checkAllRows");
    const pageIds = state.currentPageItems.map((it) => it.id);
    if (pageIds.length > 0 && pageIds.every((id) => state.selectedIds.has(id))) {
      checkAll.checked = true;
      checkAll.indeterminate = false;
    } else if (pageIds.some((id) => state.selectedIds.has(id))) {
      checkAll.checked = false;
      checkAll.indeterminate = true;
    } else {
      checkAll.checked = false;
      checkAll.indeterminate = false;
    }
  }

  function initTableSorting() {
    const table = document.getElementById("sessionsTable");
    const statusEl = document.getElementById("tableSortStatus");
    const headers = [...table.tHead.rows[0].cells];

    table.tHead.querySelectorAll("button[data-sort-col]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const col = btn.dataset.sortCol;
        const th = btn.closest("th");
        const nextDir = th.getAttribute("aria-sort") === "ascending" ? "descending" : "ascending";
        headers.forEach((h) => h.removeAttribute("aria-sort"));
        th.setAttribute("aria-sort", nextDir);

        state.detailFilter.sort_by = col;
        state.detailFilter.sort_order = nextDir === "ascending" ? "asc" : "desc";
        state.detailFilter.page = 1;
        statusEl.textContent = `已按 ${btn.textContent.trim()} ${nextDir === "ascending" ? "升序" : "降序"}排列`;
        loadSessions();
      });
    });
  }

  // ==================== 批量修改分类与删除 ====================
  const categoryDialog = document.getElementById("categoryDialog");
  const deleteDialog = document.getElementById("deleteConfirmDialog");

  function openCategoryDialog() {
    document.getElementById("catTargetCount").textContent = String(state.selectedIds.size);
    document.getElementById("modalCategoryInput").value = "";
    categoryDialog.showModal();
  }

  async function submitBatchCategory() {
    const ids = [...state.selectedIds];
    if (!ids.length) return;
    const category = document.getElementById("modalCategoryInput").value.trim();
    try {
      const res = await apiFetch("/api/sessions/category", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ids, category }),
      });
      showToast(res.message || "分类已更新");
      state.selectedIds.clear();
      loadDashboardAndSessions();
    } catch (err) {
      showToast(err.message);
    }
  }

  function openDeleteDialog(ids) {
    state.pendingDeleteIds = ids;
    document.getElementById("deleteDialogDesc").textContent =
      `确认从 SQLite 统计库移除选中的 ${ids.length} 条记录？（不会删除磁盘上的原始视频文件）`;
    deleteDialog.showModal();
  }

  async function submitBatchDelete() {
    const ids = state.pendingDeleteIds || [];
    if (!ids.length) return;
    try {
      const res = await apiFetch("/api/sessions/delete", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ids }),
      });
      ids.forEach((id) => state.selectedIds.delete(id));
      state.pendingDeleteIds = [];
      showToast(res.message || "删除成功");
      loadDashboardAndSessions();
    } catch (err) {
      showToast(err.message);
    }
  }

  // ==================== 扫描历史与异常详情 ====================
  async function loadScanLogs() {
    try {
      const logs = await apiFetch("/api/scan/logs");
      renderScanLogs(logs || []);
    } catch (err) {}
  }

  function renderScanLogs(logs) {
    const tbody = document.getElementById("tbodyScanLogs");
    tbody.replaceChildren();
    if (!logs.length) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = 11;
      td.textContent = "暂无历史扫描记录";
      td.style.textAlign = "center";
      td.style.color = "var(--text-muted)";
      tr.appendChild(td);
      tbody.appendChild(tr);
      return;
    }

    logs.forEach((lg) => {
      const tr = document.createElement("tr");
      const vals = [
        formatTimeShort(lg.started_at),
        lg.scan_path,
        lg.category || "-",
        lg.force_update ? "强制更新" : "跳过重复",
        lg.status,
      ];
      vals.forEach((v, idx) => {
        const td = document.createElement("td");
        if (idx === 1) {
          td.className = "cell-ellipsis mono";
          td.title = v;
        }
        td.textContent = v;
        tr.appendChild(td);
      });

      [lg.total_found, lg.added_count, lg.skipped_count, lg.updated_count, lg.failed_count].forEach((n) => {
        const td = document.createElement("td");
        td.className = "num";
        td.textContent = String(n);
        tr.appendChild(td);
      });

      const tdErr = document.createElement("td");
      if (lg.failed_count > 0) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-secondary btn-sm";
        btn.textContent = "查看异常";
        btn.addEventListener("click", () => showErrorDetailModal(lg.error_details));
        tdErr.appendChild(btn);
      } else {
        tdErr.textContent = "-";
      }
      tr.appendChild(tdErr);
      tbody.appendChild(tr);
    });
  }

  function showErrorDetailModal(errorDetailsJSON) {
    const list = document.getElementById("errorDetailList");
    list.replaceChildren();
    let items = [];
    try {
      items = JSON.parse(errorDetailsJSON || "[]");
    } catch (e) {}
    if (!items.length) {
      const li = document.createElement("li");
      li.textContent = "无详细错误信息";
      list.appendChild(li);
    } else {
      items.forEach((it) => {
        const li = document.createElement("li");
        const p = document.createElement("div");
        p.className = "mono";
        p.textContent = it.path;
        const r = document.createElement("div");
        r.style.color = "var(--danger)";
        r.textContent = it.reason;
        li.append(p, r);
        list.appendChild(li);
      });
    }
    document.getElementById("errorDetailDialog").showModal();
  }

  // ==================== 事件绑定与初始化 ====================
  function loadDashboardAndSessions() {
    loadDashboard();
    loadSessions();
  }

  function bindEvents() {
    document.getElementById("btnRefreshAll").addEventListener("click", () => {
      loadDashboardAndSessions();
      loadScanLogs();
      showToast("已刷新全部数据");
    });

    document.getElementById("btnChartDuration").addEventListener("click", () => {
      state.chartMetric = "duration";
      document.getElementById("btnChartDuration").classList.add("active");
      document.getElementById("btnChartSize").classList.remove("active");
      if (state.dashboardData) renderSceneBarChart(state.dashboardData.by_scene || []);
    });

    document.getElementById("btnChartSize").addEventListener("click", () => {
      state.chartMetric = "size";
      document.getElementById("btnChartSize").classList.add("active");
      document.getElementById("btnChartDuration").classList.remove("active");
      if (state.dashboardData) renderSceneBarChart(state.dashboardData.by_scene || []);
    });

    document.getElementById("globalDeviceFilter").addEventListener("change", (e) => {
      state.globalFilter.device_type = e.target.value;
      state.detailFilter.page = 1;
      loadDashboardAndSessions();
    });
    document.getElementById("globalCategoryFilter").addEventListener("change", (e) => {
      state.globalFilter.category = e.target.value;
      state.detailFilter.page = 1;
      loadDashboardAndSessions();
    });
    document.getElementById("globalDateFrom").addEventListener("change", (e) => {
      state.globalFilter.date_from = e.target.value;
      state.detailFilter.page = 1;
      loadDashboardAndSessions();
    });
    document.getElementById("globalDateTo").addEventListener("change", (e) => {
      state.globalFilter.date_to = e.target.value;
      state.detailFilter.page = 1;
      loadDashboardAndSessions();
    });
    document.getElementById("btnResetGlobalFilter").addEventListener("click", () => {
      state.globalFilter = { device_type: "all", category: "", date_from: "", date_to: "" };
      state.detailFilter.scene_name = "";
      state.detailFilter.keyword = "";
      state.detailFilter.page = 1;
      document.getElementById("globalDeviceFilter").value = "all";
      document.getElementById("globalCategoryFilter").value = "";
      document.getElementById("globalDateFrom").value = "";
      document.getElementById("globalDateTo").value = "";
      document.getElementById("detailSceneFilter").value = "";
      document.getElementById("detailKeywordInput").value = "";
      loadDashboardAndSessions();
    });

    document.getElementById("detailSceneFilter").addEventListener("change", (e) => {
      state.detailFilter.scene_name = e.target.value;
      state.detailFilter.page = 1;
      loadSessions();
    });

    let kwTimer = null;
    document.getElementById("detailKeywordInput").addEventListener("input", (e) => {
      clearTimeout(kwTimer);
      kwTimer = setTimeout(() => {
        state.detailFilter.keyword = e.target.value.trim();
        state.detailFilter.page = 1;
        loadSessions();
      }, 250);
    });

    document.getElementById("detailPageSize").addEventListener("change", (e) => {
      state.detailFilter.page_size = Number(e.target.value) || 20;
      state.detailFilter.page = 1;
      loadSessions();
    });

    document.getElementById("btnPrevPage").addEventListener("click", () => {
      if (state.detailFilter.page > 1) {
        state.detailFilter.page--;
        loadSessions();
      }
    });
    document.getElementById("btnNextPage").addEventListener("click", () => {
      if (state.detailFilter.page < state.totalPages) {
        state.detailFilter.page++;
        loadSessions();
      }
    });

    document.getElementById("checkAllRows").addEventListener("change", (e) => {
      const checked = e.target.checked;
      state.currentPageItems.forEach((it) => {
        if (checked) state.selectedIds.add(it.id);
        else state.selectedIds.delete(it.id);
      });
      loadSessions();
    });

    document.getElementById("btnBatchCategory").addEventListener("click", openCategoryDialog);
    document.querySelectorAll(".modal-cat-chip").forEach((chip) => {
      chip.addEventListener("click", () => {
        document.getElementById("modalCategoryInput").value = chip.dataset.cat || "";
      });
    });

    document.getElementById("btnBatchDelete").addEventListener("click", () => {
      openDeleteDialog([...state.selectedIds]);
    });

    document.getElementById("btnExportCSV").addEventListener("click", () => {
      const params = buildDetailQuery();
      window.location.href = `/api/export/csv?${params.toString()}`;
    });

    document.getElementById("btnReloadLogs").addEventListener("click", loadScanLogs);
  }

  async function bootstrap() {
    initThemeToggle();
    initDialogs();
    initBrowserEvents();
    initScanControls();
    initSummaryTabs();
    initTableSorting();
    bindEvents();

    connectScanEvents();
    try {
      const status = await apiFetch("/api/scan/status");
      applyScanProgress(status);
    } catch (e) {}

    loadDashboardAndSessions();
    loadScanLogs();
  }

  document.addEventListener("DOMContentLoaded", bootstrap);
})();
