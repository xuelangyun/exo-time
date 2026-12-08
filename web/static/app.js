(function () {
  "use strict";

  const state = {
    chartMetric: "duration", // duration | size
    dateTrendGrain: "day", // day | week | month
    globalFilter: {
      device_type: "all",
      category: "",
      date_from: "",
      date_to: "",
    },
    detailFilter: {
      scene_name: "",
      keyword: "",
      sort_by: "scanned_at",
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
    latestDuplicateScanId: 0,
    envCurrentOS: "",
    scanEventSource: null,
    isShuttingDown: false,
    dupDialogState: {
      scanId: 0,
      items: [],
      selectedRelPaths: new Set(),
    },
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

  // ==================== 顶栏滚动隐藏降级（不支持 scroll-state 查询时） ====================
  function initTopBarScrollFallback() {
    if (typeof CSS !== "undefined" && CSS.supports && CSS.supports("container-type", "scroll-state")) {
      return;
    }
    const bar = document.getElementById("topBar");
    if (!bar) return;
    let lastY = window.scrollY;
    window.addEventListener("scroll", () => {
      const maxScroll = Math.max(0, document.documentElement.scrollHeight - window.innerHeight);
      const y = Math.max(0, Math.min(window.scrollY, maxScroll));
      if (y === lastY) return;
      bar.classList.toggle("is-hidden", y > lastY && y > bar.offsetHeight);
      lastY = y;
    }, { passive: true });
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
        } else if (dialog.id === "exitConfirmDialog" && val === "confirm") {
          submitSafeExit();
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

  function syncScanDrawerBrief() {
    const drawer = document.getElementById("scanDrawer");
    const toggleBtn = document.getElementById("btnToggleScanDrawer");
    const brief = document.getElementById("scanSummaryBrief");
    if (!drawer || !toggleBtn || !brief) return;

    toggleBtn.setAttribute("aria-expanded", drawer.open ? "true" : "false");
    if (drawer.open) {
      brief.textContent = "点击收起";
    } else if (state.scanPaths.length > 0) {
      brief.textContent = `已选 ${state.scanPaths.length} 个目录 · 点击展开`;
    } else {
      brief.textContent = "点击展开选择目录";
    }
  }

  // ==================== 扫描控制与 SSE 进度 ====================
  function initScanControls() {
    const drawer = document.getElementById("scanDrawer");
    const toggleBtn = document.getElementById("btnToggleScanDrawer");
    if (drawer && toggleBtn) {
      toggleBtn.addEventListener("click", () => {
        drawer.open = !drawer.open;
        syncScanDrawerBrief();
        if (drawer.open) {
          drawer.scrollIntoView({ block: "nearest", behavior: "smooth" });
          document.getElementById("scanPathInput").focus();
        }
      });
      drawer.addEventListener("toggle", syncScanDrawerBrief);
    }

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
        `发现 ${prog.total_found} · 新增 ${prog.added_count} · 重复 ${prog.duplicate_count || 0} · 跳过 ${prog.skipped_count} · 更新 ${prog.updated_count} · 失败 ${prog.failed_count}${elapsedSec}`;
      document.getElementById("progressCurrentDir").textContent = prog.current_dir ? `当前：${prog.current_dir}` : "";
      if (prog.running) {
        bar.removeAttribute("value");
        const brief = document.getElementById("scanSummaryBrief");
        if (brief) brief.textContent = `扫描中 · 已发现 ${prog.total_found}`;
      } else {
        bar.value = 100;
        syncScanDrawerBrief();
      }

      const dupBanner = document.getElementById("scanDuplicateBanner");
      const dupText = document.getElementById("scanDuplicateBannerText");
      if (!prog.running && (prog.duplicate_count || 0) > 0 && prog.scan_id > 0) {
        state.latestDuplicateScanId = prog.scan_id;
        dupText.textContent = `本次扫描检测到 ${prog.duplicate_count} 条与数据库相对路径重复的记录，可补充当前环境路径或覆盖更新`;
        dupBanner.hidden = false;
      } else {
        dupBanner.hidden = true;
      }
    }

    if (state.lastScanRunning && !prog.running) {
      state.detailFilter.page = 1;
      loadDashboardAndSessions();
      loadScanLogs();
      if ((prog.duplicate_count || 0) > 0 && prog.scan_id > 0) {
        openDuplicateDialog(prog.scan_id);
      }
    }
    state.lastScanRunning = !!prog.running;
  }

  function connectScanEvents() {
    if (!("EventSource" in window) || state.isShuttingDown) return;
    const es = new EventSource("/api/scan/events");
    state.scanEventSource = es;
    es.onmessage = (e) => {
      try {
        const prog = JSON.parse(e.data);
        applyScanProgress(prog);
      } catch (err) {}
    };
    es.onerror = () => {
      es.close();
      if (state.scanEventSource === es) {
        state.scanEventSource = null;
      }
      if (!state.isShuttingDown) {
        setTimeout(connectScanEvents, 4000);
      }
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
    const orbbecDurEl = document.getElementById("kpiOrbbecDurItem");
    orbbecDurEl.textContent = `有奥比 ${formatHours(ov.orbbec_duration)}`;
    orbbecDurEl.title = formatDuration(ov.orbbec_duration);
    const nonOrbbecDurEl = document.getElementById("kpiNonOrbbecDurItem");
    nonOrbbecDurEl.textContent = `无奥比 ${formatHours(ov.non_orbbec_duration)}`;
    nonOrbbecDurEl.title = formatDuration(ov.non_orbbec_duration);

    document.getElementById("kpiTotalSize").textContent = formatBytes(ov.total_size_bytes);
    document.getElementById("kpiVideoSizeSub").textContent = `纯视频 ${formatBytes(ov.total_video_size_bytes)}`;
    document.getElementById("kpiOrbbecSizeItem").textContent = `有奥比 ${formatBytes(ov.orbbec_size_bytes)}`;
    document.getElementById("kpiNonOrbbecSizeItem").textContent = `无奥比 ${formatBytes(ov.non_orbbec_size_bytes)}`;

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

    const topItems = items.slice(0, 8);
    const metric = state.chartMetric;
    const values = topItems.map((it) => (metric === "size" ? it.total_size_bytes : it.total_duration_sec));
    const maxVal = Math.max(...values, 1);

    const rowH = 24;
    const width = 460;
    const leftPad = 135;
    const rightPad = 76;
    const barMaxW = width - leftPad - rightPad;
    const height = topItems.length * rowH + 14;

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
      const y = idx * rowH + 6;

      const labelText = item.name.length > 11 ? `${item.name.slice(0, 10)}…` : item.name;
      const text = createSVGElement("text", {
        x: leftPad - 8,
        y: y + 14,
        "text-anchor": "end",
        fill: "currentColor",
        "font-size": "11",
      });
      text.textContent = labelText;

      const track = createSVGElement("rect", {
        x: leftPad,
        y: y + 3,
        width: barMaxW,
        height: 14,
        rx: 3,
        fill: "var(--surface-muted)",
      });

      const bar = createSVGElement("rect", {
        x: leftPad,
        y: y + 3,
        width: barW,
        height: 14,
        rx: 3,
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
        x: leftPad + barMaxW + 8,
        y: y + 14,
        fill: "var(--text-muted)",
        "font-size": "11",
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
    const r = 44;
    const c = 2 * Math.PI * r;
    const orbbecDash = ratio * c;

    const svg = createSVGElement("svg", {
      viewBox: "0 0 280 190",
      width: "100%",
      height: 190,
      role: "img",
      "aria-label": "有奥比与无奥比设备对比环形图",
    });

    const bgRing = createSVGElement("circle", {
      cx: 140,
      cy: 64,
      r,
      fill: "none",
      stroke: "var(--non-orbbec)",
      "stroke-width": 16,
    });
    const fgRing = createSVGElement("circle", {
      cx: 140,
      cy: 64,
      r,
      fill: "none",
      stroke: "var(--orbbec)",
      "stroke-width": 16,
      "stroke-dasharray": `${orbbecDash} ${c}`,
      transform: "rotate(-90 140 64)",
    });

    const centerPct = createSVGElement("text", {
      x: 140,
      y: 63,
      "text-anchor": "middle",
      fill: "currentColor",
      "font-size": "15",
      "font-weight": "700",
    });
    centerPct.textContent = `${(ratio * 100).toFixed(1)}%`;

    const centerSub = createSVGElement("text", {
      x: 140,
      y: 78,
      "text-anchor": "middle",
      fill: "var(--text-muted)",
      "font-size": "10",
    });
    centerSub.textContent = "有奥比时长占比";

    svg.append(bgRing, fgRing, centerPct, centerSub);

    const legends = [
      {
        y: 130,
        color: "var(--orbbec)",
        text: `有奥比：${ov.orbbec_count}次 · ${formatDuration(ov.orbbec_duration)} · ${formatBytes(ov.orbbec_size_bytes)}`,
      },
      {
        y: 154,
        color: "var(--non-orbbec)",
        text: `无奥比：${ov.non_orbbec_count}次 · ${formatDuration(ov.non_orbbec_duration)} · ${formatBytes(ov.non_orbbec_size_bytes)}`,
      },
    ];

    legends.forEach((lg) => {
      const dot = createSVGElement("rect", {
        x: 16,
        y: lg.y,
        width: 10,
        height: 10,
        rx: 2,
        fill: lg.color,
      });
      const t1 = createSVGElement("text", {
        x: 32,
        y: lg.y + 9,
        fill: "currentColor",
        "font-size": "11",
      });
      t1.textContent = lg.text;
      svg.append(dot, t1);
    });

    container.appendChild(svg);
  }

  function formatShortHours(sec) {
    const val = Number(sec) || 0;
    if (val <= 0) return "0";
    if (val >= 3600) {
      const h = val / 3600;
      return `${h >= 100 ? Math.round(h) : Number(h.toFixed(1))}h`;
    }
    if (val >= 60) return `${Math.round(val / 60)}m`;
    return `${Math.round(val)}s`;
  }

  function parseYMDDate(ymd) {
    if (!/^\d{8}$/.test(ymd || "")) return null;
    const year = Number(ymd.slice(0, 4));
    const month = Number(ymd.slice(4, 6));
    const day = Number(ymd.slice(6, 8));
    return { year, month, day, dateObj: new Date(year, month - 1, day) };
  }

  function formatISODateFromObj(d) {
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, "0");
    const day = String(d.getDate()).padStart(2, "0");
    return `${y}-${m}-${day}`;
  }

  function aggregateDateTrend(items, grain) {
    if (grain === "day") {
      let lastYear = "";
      return items.map((it) => {
        const parsed = parseYMDDate(it.work_date);
        let label = it.work_date;
        let iso = "";
        if (parsed) {
          const yy = it.work_date.slice(2, 4);
          const mmdd = `${it.work_date.slice(4, 6)}-${it.work_date.slice(6, 8)}`;
          label = lastYear && lastYear !== yy ? `${yy}/${mmdd}` : mmdd;
          lastYear = yy;
          iso = `${it.work_date.slice(0, 4)}-${mmdd}`;
        }
        return {
          key: it.work_date,
          label,
          displayTitle: formatDateDisplay(it.work_date),
          dateFrom: iso,
          dateTo: iso,
          session_count: it.session_count || 0,
          orbbec_count: it.orbbec_count || 0,
          non_orbbec_count: it.non_orbbec_count || 0,
          total_duration_sec: it.total_duration_sec || 0,
          total_size_bytes: it.total_size_bytes || 0,
        };
      });
    }

    const bucketMap = new Map();
    items.forEach((it) => {
      const parsed = parseYMDDate(it.work_date);
      let key = it.work_date;
      let label = it.work_date;
      let displayTitle = it.work_date;
      let dateFrom = "";
      let dateTo = "";

      if (parsed) {
        if (grain === "week") {
          const monday = new Date(parsed.dateObj);
          const dayOfWeek = (monday.getDay() + 6) % 7;
          monday.setDate(monday.getDate() - dayOfWeek);
          const sunday = new Date(monday);
          sunday.setDate(monday.getDate() + 6);
          dateFrom = formatISODateFromObj(monday);
          dateTo = formatISODateFromObj(sunday);
          key = dateFrom;
          label = `${dateFrom.slice(5)}周`;
          displayTitle = `${dateFrom} ~ ${dateTo}`;
        } else {
          const yyyy = it.work_date.slice(0, 4);
          const mm = it.work_date.slice(4, 6);
          const lastDay = new Date(parsed.year, parsed.month, 0);
          key = `${yyyy}-${mm}`;
          label = `${yyyy.slice(2)}-${mm}`;
          displayTitle = `${yyyy}-${mm}`;
          dateFrom = `${yyyy}-${mm}-01`;
          dateTo = formatISODateFromObj(lastDay);
        }
      }

      let b = bucketMap.get(key);
      if (!b) {
        b = {
          key,
          label,
          displayTitle,
          dateFrom,
          dateTo,
          session_count: 0,
          orbbec_count: 0,
          non_orbbec_count: 0,
          total_duration_sec: 0,
          total_size_bytes: 0,
        };
        bucketMap.set(key, b);
      }
      b.session_count += it.session_count || 0;
      b.orbbec_count += it.orbbec_count || 0;
      b.non_orbbec_count += it.non_orbbec_count || 0;
      b.total_duration_sec += it.total_duration_sec || 0;
      b.total_size_bytes += it.total_size_bytes || 0;
    });

    return [...bucketMap.values()];
  }

  function applyDateRangeFilter(dateFrom, dateTo) {
    if (!dateFrom || !dateTo) return;
    state.globalFilter.date_from = dateFrom;
    state.globalFilter.date_to = dateTo;
    state.detailFilter.page = 1;
    document.getElementById("globalDateFrom").value = dateFrom;
    document.getElementById("globalDateTo").value = dateTo;
    loadDashboardAndSessions();
    showToast(`已筛选日期范围：${dateFrom} 至 ${dateTo}`);
  }

  function renderDateTrendChart(items) {
    const container = document.getElementById("dateChartContainer");
    const summaryEl = document.getElementById("dateTrendSummary");
    container.replaceChildren();
    if (!items.length) {
      if (summaryEl) summaryEl.textContent = "每日时长与工作数变化";
      const empty = document.createElement("div");
      empty.className = "chart-empty";
      empty.textContent = "暂无日期趋势数据";
      container.appendChild(empty);
      return;
    }

    const grain = state.dateTrendGrain || "day";
    const buckets = aggregateDateTrend(items, grain);
    const grainUnit = grain === "week" ? "周" : grain === "month" ? "月" : "天";
    const defaultSummary = `共 ${buckets.length} ${grainUnit} · 滚轮左右滑动，点击柱条筛选`;
    if (summaryEl) summaryEl.textContent = defaultSummary;

    const maxDur = Math.max(...buckets.map((b) => b.total_duration_sec), 1);
    const barW = grain === "month" ? 40 : grain === "week" ? 36 : 28;
    const barGap = grain === "month" ? 14 : grain === "week" ? 12 : 10;
    const leftPad = 10;
    const rightPad = 12;
    const topPad = 20;
    const plotH = 126;
    const bottomPad = 30;
    const plotWidth = Math.max(360, leftPad + rightPad + buckets.length * (barW + barGap));
    const height = topPad + plotH + bottomPad;

    const shell = document.createElement("div");
    shell.className = "date-chart-shell";

    // 左侧固定 Y 轴刻度（横向滚动时保持可见）
    const yAxis = document.createElement("div");
    yAxis.className = "date-chart-yaxis";
    yAxis.setAttribute("aria-hidden", "true");
    [formatShortHours(maxDur), formatShortHours(maxDur / 2), "0"].forEach((lbl) => {
      const span = document.createElement("span");
      span.textContent = lbl;
      yAxis.appendChild(span);
    });

    const scrollBox = document.createElement("div");
    scrollBox.className = "date-chart-scroll";

    const svg = createSVGElement("svg", {
      viewBox: `0 0 ${plotWidth} ${height}`,
      width: plotWidth,
      height: height,
      role: "img",
      "aria-label": "按日期采集时长趋势柱状图",
    });
    svg.style.width = `${plotWidth}px`;
    svg.style.minWidth = `${plotWidth}px`;
    svg.style.height = `${height}px`;

    // 水平参考线（0%、50%、100%）
    [
      { y: topPad, dashed: true },
      { y: topPad + plotH / 2, dashed: true },
      { y: topPad + plotH, dashed: false },
    ].forEach((lineDef) => {
      const attrs = {
        x1: 0,
        y1: lineDef.y,
        x2: plotWidth,
        y2: lineDef.y,
        stroke: "var(--border)",
      };
      if (lineDef.dashed) {
        attrs["stroke-dasharray"] = "3 3";
        attrs.opacity = "0.65";
      }
      svg.appendChild(createSVGElement("line", attrs));
    });

    buckets.forEach((b, i) => {
      const x = leftPad + i * (barW + barGap);
      const h = Math.max(4, (b.total_duration_sec / maxDur) * plotH);
      const y = topPad + plotH - h;

      const group = createSVGElement("g", {
        class: "trend-bar-group",
        tabindex: "0",
        role: "button",
        "aria-label": `${b.displayTitle}，${formatDuration(b.total_duration_sec)}，${b.session_count} 次`,
      });

      const hitArea = createSVGElement("rect", {
        x: x - barGap / 2,
        y: topPad,
        width: barW + barGap,
        height: plotH + bottomPad,
        fill: "transparent",
      });

      const rect = createSVGElement("rect", {
        class: "trend-bar-rect",
        x,
        y,
        width: barW,
        height: h,
        rx: 3,
        fill: "var(--accent)",
      });

      const detailText = `${b.displayTitle} · ${formatDuration(b.total_duration_sec)} · ${b.session_count}次（奥比 ${b.orbbec_count} / 无奥比 ${b.non_orbbec_count}）· ${formatBytes(b.total_size_bytes)}`;
      const tip = createSVGElement("title");
      tip.textContent = detailText;

      const valTxt = createSVGElement("text", {
        x: x + barW / 2,
        y: y - 5,
        "text-anchor": "middle",
        fill: "var(--text-muted)",
        "font-size": "10",
      });
      valTxt.textContent = formatShortHours(b.total_duration_sec);

      const dateTxt = createSVGElement("text", {
        x: x + barW / 2,
        y: topPad + plotH + 17,
        "text-anchor": "middle",
        fill: "var(--text-muted)",
        "font-size": "10",
      });
      dateTxt.textContent = b.label;

      const showHover = () => {
        if (summaryEl) summaryEl.textContent = detailText;
      };
      const restoreSummary = () => {
        if (summaryEl) summaryEl.textContent = defaultSummary;
      };
      group.addEventListener("mouseenter", showHover);
      group.addEventListener("focus", showHover);
      group.addEventListener("mouseleave", restoreSummary);
      group.addEventListener("blur", restoreSummary);
      group.addEventListener("click", () => applyDateRangeFilter(b.dateFrom, b.dateTo));
      group.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          applyDateRangeFilter(b.dateFrom, b.dateTo);
        }
      });

      group.append(tip, hitArea, rect, valTxt, dateTxt);
      svg.appendChild(group);
    });

    scrollBox.addEventListener("wheel", (e) => {
      if (scrollBox.scrollWidth <= scrollBox.clientWidth) return;
      if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
        e.preventDefault();
        scrollBox.scrollLeft += e.deltaY;
      }
    }, { passive: false });

    scrollBox.appendChild(svg);
    shell.append(yAxis, scrollBox);
    container.appendChild(shell);

    // 多天数据时默认滚动到最新日期所在右侧视口
    requestAnimationFrame(() => {
      scrollBox.scrollLeft = scrollBox.scrollWidth;
    });
  }

  // ==================== 多维汇总 Tab 与表格（遵循 Modern Web Guidance tabs） ====================
  function initSummaryTabs() {
    const tablist = document.getElementById("summaryTablist");
    const tabs = [...tablist.querySelectorAll('[role="tab"]')];

    function activateTab(selected, shouldScroll) {
      tabs.forEach((tab) => {
        const isTarget = tab === selected;
        tab.setAttribute("aria-selected", isTarget ? "true" : "false");
        const panel = document.getElementById(tab.dataset.panel);
        if (!panel) return;
        if (isTarget) {
          panel.hidden = false;
          panel.tabIndex = 0;
        } else {
          panel.hidden = "until-found";
          panel.removeAttribute("tabindex");
        }
      });
      if (shouldScroll) {
        selected.scrollIntoView({ block: "nearest", inline: "nearest", container: "nearest" });
      }
    }

    tabs.forEach((tab, idx) => {
      tab.addEventListener("click", () => activateTab(tab, true));
      tab.addEventListener("keydown", (e) => {
        if (e.key === "ArrowRight") {
          e.preventDefault();
          const next = tabs[(idx + 1) % tabs.length];
          next.focus();
          activateTab(next, true);
        } else if (e.key === "ArrowLeft") {
          e.preventDefault();
          const prev = tabs[(idx - 1 + tabs.length) % tabs.length];
          prev.focus();
          activateTab(prev, true);
        }
      });

      const panel = document.getElementById(tab.dataset.panel);
      if (panel) {
        panel.addEventListener("beforematch", () => {
          activateTab(tab, true);
        });
      }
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
    const historyBadge = document.getElementById("historyBadge");
    tbody.replaceChildren();

    let totalPendingDup = 0;
    if (!logs.length) {
      if (historyBadge) {
        historyBadge.textContent = "0";
        historyBadge.classList.remove("has-pending");
      }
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
      const actionWrap = document.createElement("div");
      actionWrap.className = "btn-group";

      if ((lg.duplicate_count || 0) > 0) {
        let dupItems = [];
        try {
          dupItems = JSON.parse(lg.duplicate_details || "[]");
        } catch (e) {}
        const pendingCnt = dupItems.filter((it) => it.resolution === "pending").length;
        totalPendingDup += pendingCnt;
        const dupBtn = document.createElement("button");
        dupBtn.type = "button";
        dupBtn.className = "btn btn-secondary btn-sm";
        dupBtn.textContent = pendingCnt > 0
          ? `处理重复 (${pendingCnt}/${lg.duplicate_count})`
          : `查看重复 (${lg.duplicate_count})`;
        dupBtn.addEventListener("click", () => openDuplicateDialog(lg.id));
        actionWrap.appendChild(dupBtn);
      }

      if (lg.failed_count > 0) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-secondary btn-sm";
        btn.textContent = "查看异常";
        btn.addEventListener("click", () => showErrorDetailModal(lg.error_details));
        actionWrap.appendChild(btn);
      }

      if (actionWrap.childElementCount > 0) {
        tdErr.appendChild(actionWrap);
      } else {
        tdErr.textContent = "-";
      }
      tr.appendChild(tdErr);
      tbody.appendChild(tr);
    });

    if (historyBadge) {
      historyBadge.classList.toggle("has-pending", totalPendingDup > 0);
      historyBadge.textContent = totalPendingDup > 0
        ? `${logs.length} · 待处理${totalPendingDup}`
        : String(logs.length);
    }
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

  // ==================== 环境设置弹窗（分操作系统配置 ffprobe 路径） ====================
  const envSettingsDialog = document.getElementById("envSettingsDialog");

  function getEnvInputByOS(osType) {
    if (osType === "windows") return document.getElementById("ffprobeInputWindows");
    if (osType === "darwin") return document.getElementById("ffprobeInputDarwin");
    return document.getElementById("ffprobeInputLinux");
  }

  function formatOSLabel(osType) {
    if (osType === "windows") return "Windows";
    if (osType === "darwin") return "macOS";
    if (osType === "both") return "Windows + Linux";
    if (osType === "linux") return "Linux";
    return osType || "-";
  }

  async function openEnvSettingsDialog() {
    const resultEl = document.getElementById("ffprobeTestResult");
    resultEl.hidden = true;
    resultEl.textContent = "";
    resultEl.className = "ffprobe-test-result";

    try {
      const data = await apiFetch("/api/settings/env");
      state.envCurrentOS = data.current_os || "linux";
      document.getElementById("envCurrentOSBadge").textContent = formatOSLabel(state.envCurrentOS);

      (data.settings || []).forEach((item) => {
        const input = getEnvInputByOS(item.os_type);
        if (input) input.value = item.ffprobe_path || "";
      });

      document.querySelectorAll(".env-setting-item").forEach((box) => {
        const isCurrent = box.dataset.os === state.envCurrentOS;
        box.classList.toggle("is-current", isCurrent);
        const tag = box.querySelector(".env-current-tag");
        if (tag) tag.hidden = !isCurrent;
      });

      envSettingsDialog.showModal();
    } catch (err) {
      showToast(`读取环境设置失败：${err.message}`);
    }
  }

  async function submitEnvSettings(e) {
    e.preventDefault();
    const payload = {
      settings: [
        { os_type: "windows", ffprobe_path: document.getElementById("ffprobeInputWindows").value.trim() },
        { os_type: "linux", ffprobe_path: document.getElementById("ffprobeInputLinux").value.trim() },
        { os_type: "darwin", ffprobe_path: document.getElementById("ffprobeInputDarwin").value.trim() },
      ],
    };
    try {
      const res = await apiFetch("/api/settings/env", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      showToast(res.message || "环境配置已保存");
      envSettingsDialog.close();
    } catch (err) {
      showToast(`保存配置失败：${err.message}`);
    }
  }

  async function testCurrentEnvFFprobe() {
    const curInput = getEnvInputByOS(state.envCurrentOS);
    const ffprobePath = curInput ? curInput.value.trim() : "";
    const resultEl = document.getElementById("ffprobeTestResult");
    resultEl.hidden = false;
    resultEl.className = "ffprobe-test-result";
    resultEl.textContent = "正在检测当前环境 ffprobe...";

    try {
      const res = await apiFetch("/api/settings/ffprobe/test", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ffprobe_path: ffprobePath }),
      });
      if (res.ok) {
        resultEl.classList.add("is-ok");
        resultEl.textContent = res.version ? `${res.message}（${res.version}）` : res.message;
      } else {
        resultEl.classList.add("is-err");
        resultEl.textContent = res.message || "ffprobe 检测失败";
      }
    } catch (err) {
      resultEl.classList.add("is-err");
      resultEl.textContent = `检测异常：${err.message}`;
    }
  }

  function initEnvSettingsDialog() {
    document.getElementById("btnOpenSettings").addEventListener("click", openEnvSettingsDialog);
    document.getElementById("btnCloseSettingsDialog").addEventListener("click", () => envSettingsDialog.close());
    document.getElementById("btnCancelSettings").addEventListener("click", () => envSettingsDialog.close());
    document.getElementById("envSettingsForm").addEventListener("submit", submitEnvSettings);
    document.getElementById("btnTestFFprobe").addEventListener("click", testCurrentEnvFFprobe);
  }

  // ==================== 重复记录对比与后续处理弹窗 ====================
  const duplicateDialog = document.getElementById("duplicateDialog");

  function resolutionLabel(res) {
    switch (res) {
      case "pending":
        return { text: "待处理", cls: "badge badge-pending" };
      case "ignored":
        return { text: "已忽略", cls: "badge badge-muted" };
      case "path_merged":
        return { text: "已补路径", cls: "badge badge-done" };
      case "overwritten":
        return { text: "已覆盖", cls: "badge badge-done" };
      default:
        return { text: res || "-", cls: "badge badge-muted" };
    }
  }

  async function openDuplicateDialog(scanId) {
    if (!scanId) return;
    try {
      const items = await apiFetch(`/api/scan/duplicates?scan_id=${encodeURIComponent(String(scanId))}`);
      state.dupDialogState.scanId = scanId;
      state.dupDialogState.items = items || [];
      state.dupDialogState.selectedRelPaths = new Set(
        state.dupDialogState.items.filter((it) => it.resolution === "pending").map((it) => it.rel_dir_path)
      );
      renderDuplicateItems();
      duplicateDialog.showModal();
    } catch (err) {
      showToast(`加载重复明细失败：${err.message}`);
    }
  }

  function renderDuplicateItems() {
    const items = state.dupDialogState.items;
    const pendingCount = items.filter((it) => it.resolution === "pending").length;
    document.getElementById("dupSummaryText").textContent =
      `共 ${items.length} 条重复记录（待处理 ${pendingCount} 条）`;

    const tbody = document.getElementById("tbodyDuplicateItems");
    tbody.replaceChildren();

    if (!items.length) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = 5;
      td.textContent = "本次扫描没有重复记录";
      td.style.textAlign = "center";
      td.style.color = "var(--text-muted)";
      tr.appendChild(td);
      tbody.appendChild(tr);
      updateDupActionButtons();
      return;
    }

    items.forEach((it) => {
      const tr = document.createElement("tr");

      const tdCheck = document.createElement("td");
      tdCheck.className = "col-check";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = state.dupDialogState.selectedRelPaths.has(it.rel_dir_path);
      cb.setAttribute("aria-label", `选择重复记录 ${it.rel_dir_path}`);
      cb.addEventListener("change", () => {
        if (cb.checked) state.dupDialogState.selectedRelPaths.add(it.rel_dir_path);
        else state.dupDialogState.selectedRelPaths.delete(it.rel_dir_path);
        updateDupActionButtons();
      });
      tdCheck.appendChild(cb);
      tr.appendChild(tdCheck);

      const tdRel = document.createElement("td");
      tdRel.className = "mono dup-meta-line";
      tdRel.textContent = it.rel_dir_path;
      tr.appendChild(tdRel);

      const tdOld = document.createElement("td");
      const oldHead = document.createElement("div");
      oldHead.textContent = `环境：${formatOSLabel(it.existing_source_os)} · ${formatDuration(it.existing_duration_sec)} · ${formatBytes(it.existing_total_size_bytes)}`;
      tdOld.appendChild(oldHead);
      if (it.existing_win_dir_path) {
        const winLine = document.createElement("div");
        winLine.className = "mono dup-meta-line";
        winLine.textContent = `Win: ${it.existing_win_dir_path}`;
        tdOld.appendChild(winLine);
      }
      if (it.existing_linux_dir_path) {
        const linuxLine = document.createElement("div");
        linuxLine.className = "mono dup-meta-line";
        linuxLine.textContent = `Linux: ${it.existing_linux_dir_path}`;
        tdOld.appendChild(linuxLine);
      }
      tr.appendChild(tdOld);

      const tdNew = document.createElement("td");
      const newHead = document.createElement("div");
      newHead.textContent = `本次：${formatOSLabel(it.new_scan_os)}${it.new_category ? ` · 分类 ${it.new_category}` : ""}`;
      const newPath = document.createElement("div");
      newPath.className = "mono dup-meta-line";
      newPath.textContent = it.new_dir_path;
      tdNew.append(newHead, newPath);
      tr.appendChild(tdNew);

      const tdStatus = document.createElement("td");
      const badgeInfo = resolutionLabel(it.resolution);
      const badge = document.createElement("span");
      badge.className = badgeInfo.cls;
      badge.textContent = badgeInfo.text;
      tdStatus.appendChild(badge);
      tr.appendChild(tdStatus);

      tbody.appendChild(tr);
    });

    updateDupActionButtons();
  }

  function updateDupActionButtons() {
    const items = state.dupDialogState.items;
    const selectedCount = state.dupDialogState.selectedRelPaths.size;
    document.getElementById("btnDupIgnore").disabled = selectedCount === 0;
    document.getElementById("btnDupMergePath").disabled = selectedCount === 0;
    document.getElementById("btnDupOverwrite").disabled = selectedCount === 0;

    const checkAll = document.getElementById("checkAllDupRows");
    if (items.length > 0 && items.every((it) => state.dupDialogState.selectedRelPaths.has(it.rel_dir_path))) {
      checkAll.checked = true;
      checkAll.indeterminate = false;
    } else if (selectedCount > 0) {
      checkAll.checked = false;
      checkAll.indeterminate = true;
    } else {
      checkAll.checked = false;
      checkAll.indeterminate = false;
    }
  }

  async function resolveSelectedDuplicates(action) {
    const relPaths = [...state.dupDialogState.selectedRelPaths];
    if (!relPaths.length || !state.dupDialogState.scanId) return;

    try {
      const res = await apiFetch("/api/scan/duplicates/resolve", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          scan_id: state.dupDialogState.scanId,
          rel_dir_paths: relPaths,
          action,
        }),
      });
      state.dupDialogState.items = res.items || [];
      state.dupDialogState.selectedRelPaths = new Set(
        state.dupDialogState.items.filter((it) => it.resolution === "pending").map((it) => it.rel_dir_path)
      );
      renderDuplicateItems();

      if (res.failed_count > 0 && res.errors && res.errors.length > 0) {
        showToast(`${res.message}（${res.errors[0].reason}）`);
      } else {
        showToast(res.message || "重复记录处理完成");
      }

      loadDashboardAndSessions();
      loadScanLogs();
    } catch (err) {
      showToast(`处理失败：${err.message}`);
    }
  }

  function initDuplicateDialog() {
    document.getElementById("btnOpenLatestDuplicates").addEventListener("click", () => {
      if (state.latestDuplicateScanId > 0) {
        openDuplicateDialog(state.latestDuplicateScanId);
      }
    });
    document.getElementById("btnCloseDuplicateDialog").addEventListener("click", () => duplicateDialog.close());
    document.getElementById("btnCloseDuplicateFooter").addEventListener("click", () => duplicateDialog.close());
    document.getElementById("checkAllDupRows").addEventListener("change", (e) => {
      const checked = e.target.checked;
      state.dupDialogState.items.forEach((it) => {
        if (checked) state.dupDialogState.selectedRelPaths.add(it.rel_dir_path);
        else state.dupDialogState.selectedRelPaths.delete(it.rel_dir_path);
      });
      renderDuplicateItems();
    });
    document.getElementById("btnDupIgnore").addEventListener("click", () => resolveSelectedDuplicates("ignore"));
    document.getElementById("btnDupMergePath").addEventListener("click", () => resolveSelectedDuplicates("merge_path"));
    document.getElementById("btnDupOverwrite").addEventListener("click", () => resolveSelectedDuplicates("overwrite"));
  }

  // ==================== 安全退出确认与优雅停机 ====================
  const exitConfirmDialog = document.getElementById("exitConfirmDialog");

  async function submitSafeExit() {
    state.isShuttingDown = true;
    const btnExit = document.getElementById("btnSafeExit");
    if (btnExit) btnExit.disabled = true;

    if (state.scanEventSource) {
      state.scanEventSource.close();
      state.scanEventSource = null;
    }

    showToast("正在安全保存数据并退出服务...");
    try {
      await apiFetch("/api/system/shutdown", { method: "POST" });
    } catch (err) {
      // 若服务在返回前完成停机或连接提前断开，同样展示已安全退出状态
    }
    const overlay = document.getElementById("shutdownOverlay");
    if (overlay) {
      overlay.hidden = false;
    }
  }

  function initSafeExit() {
    const btnExit = document.getElementById("btnSafeExit");
    if (btnExit && exitConfirmDialog) {
      btnExit.addEventListener("click", () => {
        const desc = document.getElementById("exitDialogDesc");
        if (desc) {
          desc.textContent = state.lastScanRunning
            ? "当前正在执行磁盘扫描，安全退出将先取消扫描并等待当前批次数据落盘后再关闭本地服务进程。"
            : "将等待数据库事务安全落盘后关闭本地服务进程，此操作不会删除任何统计数据。";
        }
        exitConfirmDialog.showModal();
      });
    }

    const btnCloseTab = document.getElementById("btnCloseTab");
    if (btnCloseTab) {
      btnCloseTab.addEventListener("click", () => {
        window.close();
        showToast("浏览器限制自动关闭标签页，请手动关闭当前页面");
      });
    }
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

    const trendGrainButtons = [
      document.getElementById("btnTrendDay"),
      document.getElementById("btnTrendWeek"),
      document.getElementById("btnTrendMonth"),
    ];
    trendGrainButtons.forEach((btn) => {
      if (!btn) return;
      btn.addEventListener("click", () => {
        state.dateTrendGrain = btn.dataset.grain || "day";
        trendGrainButtons.forEach((b) => b && b.classList.toggle("active", b === btn));
        if (state.dashboardData) renderDateTrendChart(state.dashboardData.by_date || []);
      });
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
    initTopBarScrollFallback();
    initDialogs();
    initSafeExit();
    initEnvSettingsDialog();
    initDuplicateDialog();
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
