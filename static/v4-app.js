// CloudGather V4 · 核心状态、任务三布局、抽屉详情、弹窗表单与真实后端接入

const $ = (s) => document.querySelector(s);
const main = $('main');
const modal = $('#modal');
const panel = $('#panel');

const paths = {
    lines: 'M4 5h16M4 12h16M4 19h16',
    split: 'M3 4h18v16H3zM10 4v16',
    disk: 'M3 13l3-8h12l3 8v6H3zM3 13h18M7 16h1m3 0h1',
    pencil: 'M4 16L17 3l4 4L8 20l-5 1zM14 6l4 4',
    user: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M4 21a8 7 0 0 1 16 0',
    cloud: 'M7 19a5 5 0 0 1-1-10 7 7 0 0 1 13 2 4 4 0 0 1-1 8Z',
    dir: 'M3 6q0-2 2-2h5l2 3h7q2 0 2 2v9q0 2-2 2H5q-2 0-2-2z',
    home: 'M3 4h7v7H3z M14 4h7v7h-7z M3 15h7v6H3z M14 15h7v6h-7z',
    log: 'M6 3h12q2 0 2 2v14q0 2-2 2H6q-2 0-2-2V5Q4 3 6 3 M8 8h8M8 12h8M8 16h5',
    gear: 'M10 3h4l.7 2.2 2.1 1.2 2.3-.4 2 3.5-1.6 1.8v2.1l1.4 1.6-2 3.5-2.3-.5-2 1.2L14 22h-4l-.7-2.8-2-1.2-2.3.5-2-3.5 1.5-1.7v-2.4L3 9.5 5 6l2.2.4 2-1.2z M15.4 12.5a3.4 3.4 0 1 1-6.8 0 3.4 3.4 0 1 1 6.8 0',
    bell: 'M4 17h16l-2-4V9a6 6 0 0 0-12 0v4zM10 20q2 2 4 0M12 2v1',
    plus: 'M12 4v16M4 12h16',
    search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0M16 16l5 5',
    filter: 'M3 7h4m4 0h10M3 17h10m4 0h4M11 7a2 2 0 1 1-4 0 2 2 0 1 1 4 0M17 17a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
    clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2',
    arr: 'M3 12h18m-5-5 5 5-5 5',
    down: 'M6 9l6 6 6-6',
    x: 'M6 6l12 12M6 18 18 6',
    play: 'M7 4.8Q7 4 8 4.5l12 7q1 .5 0 1l-12 7q-1 .5-1-.5Z',
    pause: 'M7 5h2v14H7zM15 5h2v14h-2z',
    more: 'M5 12h.1M12 12h.1M19 12h.1',
    check: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M8 12l3 3 5-6',
    sync: 'M20 9a8.5 8.5 0 0 0-15-3L3 9m0-5v5h5M4 15a8.5 8.5 0 0 0 15 3l2-3m0 5v-5h-5',
    film: 'M4 5h16v14H4z M8 5v14m8-14v14M4 10h4m8 0h4M4 14h4m8 0h4',
    tv: 'M3 6h18v13H3z M9 22h6M9 2l3 4 3-4',
    layers: 'M2 8l10-5 10 5-10 5zM2 12l10 5 10-5M2 16l10 5 10-5',
    music: 'M9 18V6l11-3v12M9 18a3 3 0 1 1-6 0 3 3 0 1 1 6 0M20 15a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
    shield: 'M12 3l7 3v6c0 4.5-3 7.8-7 9-4-1.2-7-4.5-7-9V6l7-3z',
    copy: 'M9 9h11v11H9z M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1',
    robot: 'M4 8h16v11H4z M12 3v5 M9 13h.1 M15 13h.1 M8 16h8',
    database: 'M4 6c0 1.7 3.6 3 8 3s8-1.3 8-3-3.6-3-8-3-8 1.3-8 3z M4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6 M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3',
    eye: 'M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6z M12 12a2 2 0 1 0 0-.1',
};

function ic(k, n = 18) {
    return (
        '<svg width="' + n + '" height="' + n + '" viewBox="0 0 24 24" stroke="currentColor" stroke-width="' +
        (k === 'more' ? 3.4 : 1.75) + '" stroke-linecap="round" stroke-linejoin="round" fill="' +
        (['pause', 'play'].includes(k) ? 'currentColor' : 'none') + '"><path d="' + (paths[k] || paths.cloud) + '"/></svg>'
    );
}

const btn = (k, t, f, c = '') =>
    '<button class="icon ' + c + '" title="' + esc(t) + '" aria-label="' + esc(t) + '" onclick="' + f + '">' +
    ic(k, k === 'play' || k === 'pause' ? 15 : 20) + '</button>';

const esc = (v) =>
    String(v == null ? '' : v)
        .replaceAll('&', '&amp;')
        .replaceAll('<', '&lt;')
        .replaceAll('"', '&quot;')
        .replaceAll('>', '&gt;');

const escJs = (v) => String(v == null ? '' : v).replace(/\\/g, '\\\\').replace(/'/g, "\\'");

const viewNames = ['列表', '流向卡片', '分栏工作台'];
const states = ['同步中', '已完成', '已暂停', '等待中', '异常'];
const types = ['网盘备份', 'STRM'];
const pages = ['概览', 'OpenList', '工具箱', '日志', '设置'];

let pref = JSON.parse(localStorage.cg_ui || 'null') || { skin: 0, view: 1, compact: false, dark: false, icons: {} };
if (typeof pref.skin !== 'number') pref.skin = 0;
if (typeof pref.view !== 'number') pref.view = 1;
if (!pref.icons) pref.icons = {};
const savePref = () => { localStorage.cg_ui = JSON.stringify(pref); };

let page = 0;
let typeFilter = 0;
let statusId = -1;
let searchQ = '';
let searching = false;
let toastTimer = null;

let statusData = {};
let syncTasksRaw = [];
let strmTasksRaw = [];
let allTasks = [];
let allRunsCache = [];
let selectedTaskKey = null;
let detailTaskKey = null;
let olState = { configured: false, connected: false, url: '', has_token: false, has_password: false, latency_ms: null, error: '', user: null };

function toast(s) {
    const el = $('#toast');
    el.textContent = s;
    el.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, 2600);
}

async function api(url, opts = {}) {
    try {
        const resp = await fetch(url, opts);
        const data = await resp.json().catch(() => ({}));
        if (!resp.ok && data.success === undefined) {
            data.success = false;
            if (!data.error) data.error = 'HTTP ' + resp.status;
        }
        return data;
    } catch (err) {
        return { success: false, error: err.message || '网络异常' };
    }
}

function fmtBytes(bytes) {
    const b = Number(bytes || 0);
    if (b <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(units.length - 1, Math.floor(Math.log(b) / Math.log(1024)));
    return (b / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1) + ' ' + units[i];
}

function fmtTime(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return esc(iso);
    return d.toLocaleString('zh-CN', { hour12: false });
}

function calcSkipped(s) {
    if (!s || typeof s !== 'object') return 0;
    if (typeof s.skipped === 'number') return s.skipped;
    return (s.skipped_ignored || 0) + (s.skipped_active || 0) + (s.skipped_unchanged || 0) + (s.skipped_filtered || 0);
}

function triggerLabel(src) {
    return { manual: '手动', schedule: '定时', cron: '定时', recovery: '自动恢复', manual_overwrite: '全量覆盖', bot: 'Bot' }[src] || (src || '-');
}

function runStateLabel(st) {
    return {
        QUEUED: '排队中', CHECKING: '检查中', RUNNING: '运行中', SUCCEEDED: '已完成', SUCCESS: '已完成',
        PARTIAL_FAILED: '部分失败', WAITING_RECOVERY: '等待恢复', NEEDS_RECONCILE: '待核对',
        FAILED: '失败', CANCELLED: '已取消', INTERRUPTED: '已中断',
    }[st] || st || '未知';
}

function normalizeTasks(syncList, strmList) {
    const mapOne = (raw, kind) => {
        const isSync = kind === 'sync';
        const key = kind + ':' + raw.id;
        const lr = raw.last_run || null;
        const rawStatus = raw.status || 'IDLE';
        const isRunning = rawStatus === 'RUNNING' || rawStatus === 'QUEUED';
        let stateCode = 3;
        if (isRunning) stateCode = 0;
        else if (rawStatus === 'ERROR' || (lr && ['FAILED', 'PARTIAL_FAILED', 'NEEDS_RECONCILE'].includes(lr.state))) stateCode = 4;
        else if (!raw.enabled || rawStatus === 'WAITING_RECOVERY') stateCode = 2;
        else if (raw.stats || (lr && lr.state === 'SUCCEEDED') || raw.last_run_time) stateCode = 1;

        const prog = raw.progress || {};
        const scanning = isRunning && (Boolean(prog.scanning) || prog.percent === null || prog.percent === undefined);
        let pct = 0;
        if (isRunning) pct = scanning ? 0 : Math.min(100, Math.max(0, Number(prog.percent || 0)));
        else if (stateCode === 1) pct = 100;

        const s = raw.stats || (lr && lr.stats) || null;
        const schedText = raw.schedule_type === 'CRON' ? (raw.cron_expression || 'Cron') : ('每 ' + (raw.interval || 300) + ' 秒');
        const defaultIcon = isSync ? 0 : 2;
        const iconIdx = typeof pref.icons[key] === 'number' ? pref.icons[key] : defaultIcon;

        return {
            key, id: raw.id, kind, typeIdx: isSync ? 0 : 1, name: raw.name || '未命名',
            src: isSync ? raw.source_path : raw.source_dir,
            dst: isSync ? raw.target_path : raw.target_dir,
            targetType: isSync ? (raw.target_type || 'LOCAL') : 'LOCAL',
            schedText, stateCode, rawStatus, enabled: !!raw.enabled,
            pct, scanning, prog, stats: s, lastRun: lr,
            lastRunTime: (lr && (lr.finished_at || lr.started_at)) || raw.last_run_time,
            lastError: raw.last_error || (lr && lr.error_code) || '',
            iconIdx, raw,
        };
    };
    return [
        ...(syncList || []).map((t) => mapOne(t, 'sync')),
        ...(strmList || []).map((t) => mapOne(t, 'strm')),
    ];
}

async function refreshAll(isPoll = false) {
    const [st, tk, sk, rn] = await Promise.all([
        api('/api/status'),
        api('/api/tasks'),
        api('/api/strm/tasks'),
        api('/api/runs?limit=60'),
    ]);
    if (st && st.system) statusData = st;
    if (tk && Array.isArray(tk.tasks)) syncTasksRaw = tk.tasks;
    if (sk && Array.isArray(sk.tasks)) strmTasksRaw = sk.tasks;
    if (rn && Array.isArray(rn.runs)) allRunsCache = rn.runs;
    allTasks = normalizeTasks(syncTasksRaw, strmTasksRaw);
    if (isPoll && (modal.open || panel.open || page !== 0 || document.querySelector('.menu') || document.activeElement?.id === 'find')) return;
    if (!modal.open && !panel.open) render();
}

async function refreshOpenListMeta() {
    const cfg = await api('/api/settings/openlist');
    const c = (cfg && cfg.config) || {};
    olState.url = c.url || '';
    olState.username = c.username || '';
    olState.public_url = c.public_url || '';
    olState.has_token = !!c.has_token;
    olState.has_password = !!c.has_password;
    olState.configured = !!olState.url;
    if (olState.url) {
        const br = await api('/api/openlist/browse?path=/');
        olState.connected = !!br.connected;
        olState.latency_ms = br.latency_ms;
        olState.error = br.error || '';
        if (br.connected && olBrowsePath === '/') olBrowseItems = br.items || [];
    } else {
        olState.connected = false;
        olBrowseItems = [];
    }
}

function go(n) {
    page = n;
    if (modal.open) modal.close();
    render();
}

function syncHeader() {
    const navEl = $('nav');
    if (navEl && !navEl.children.length) {
        const navIcons = ['home', 'cloud', 'layers', 'log', 'gear'];
        navEl.innerHTML = [0, 1, 2, 3, 4]
            .map((i) => '<button type="button" onclick="go(' + i + ')">' + ic(navIcons[i]) + pages[i] + '</button>')
            .join('');
    }
    if (navEl) {
        Array.from(navEl.children).forEach((el, i) => {
            el.classList.toggle('on', page === i);
            if (page === i) el.setAttribute('aria-current', 'page');
            else el.removeAttribute('aria-current');
        });
    }
    const toolsEl = $('#tools');
    if (toolsEl && !toolsEl.children.length) {
        toolsEl.innerHTML =
            btn('search', '快速操作 Ctrl + K', 'commands()') +
            '<button type="button" class="skinBtn" title="切换界面风格" onclick="theme()"><i></i>外观' + ic('down', 14) + '</button>' +
            btn('bell', '最近动态', 'updates()') +
            '<button type="button" class="avatar" title="系统设置" onclick="go(4)">' + ic('user', 19) + '</button>';
    }
}

function render() {
    const skinCls = skins[pref.skin] || 'peach';
    const isDark = pref.skin === 3;
    document.body.className =
        ([1, 2].includes(pref.view) && page === 0 ? (pref.view === 1 ? 'cards ' : 'desk ') : '') +
        skinCls + ' ' + (isDark ? 'dark ' : '') + (pref.compact ? 'compact' : '');

    syncHeader();

    if (page === 1) { renderOpenListPage(); return; }
    if (page === 2) { renderToolboxPage(); return; }
    if (page === 3) { renderLogsPage(); return; }
    if (page === 4) { renderSettingsPage(); return; }

    const activeCount = allTasks.filter((t) => t.stateCode === 0).length;
    const schedRunning = !!statusData.running;
    const sys = statusData.system || {};
    const heroLabel = activeCount > 0 ? '正在同步' : (schedRunning ? '调度器运行中' : '调度器未运行');
    const heroMain = activeCount > 0 ? '<b>' + activeCount + '</b> 个任务运行中' : '<b>' + allTasks.length + '</b> 个已配置任务';
    const olText = olState.connected ? '已连接' : (olState.configured ? '异常' : '未配置');

    main.innerHTML =
        '<section class="hero">' +
            illustration(pref.skin) +
            '<div class="label"><i class="pulse" style="' + ((activeCount > 0 || schedRunning) ? '' : 'background:#95a2b2;box-shadow:none') + '"></i>' + heroLabel + '</div>' +
            '<div class="speed">' + heroMain + '</div>' +
            '<div class="stat">' +
                '<span>等待队列<strong>' + Number(statusData.queue_size || 0) + '</strong></span>' +
                '<span>OpenList<strong>' + olText + '</strong></span>' +
                '<span>CPU / 内存<strong>' + Math.round(sys.cpu_percent || 0) + '% · ' + Math.round(sys.memory_percent || 0) + '%</strong></span>' +
            '</div>' +
        '</section>' +
        '<div class="flex"><h1>同步任务</h1><div class="tools">' + cloudBtn() + '<button class="primary" onclick="openTaskEditor(null)">' + ic('plus', 19) + '新建任务</button></div></div>' +
        '<div class="bar flex"><div class="tabs"></div><div class="tools">' + viewbar() + btn('search', '搜索任务', 'toggleSearch()', searching ? 'on' : '') + '<div class="relative">' + btn('filter', '筛选状态', 'filterMenu(this)', statusId >= 0 ? 'on' : '') + '</div></div></div>' +
        '<div id="searchbox"></div><div id="list"></div>';

    if (searching) renderSearchBox();
    renderTaskList();
}

function cloudBtn() {
    return '<button class="connect ' + (olState.connected ? 'linked' : '') + '" onclick="go(1)" title="OpenList 连接中心">' + ic('cloud', 19) + 'OpenList</button>';
}

function viewbar() {
    return '<div class="views" role="group" aria-label="任务布局">' +
        viewNames.map((n, i) => '<button aria-label="' + n + '" title="' + n + '" aria-pressed="' + (pref.view === i) + '" onclick="chooseView(' + i + ')">' + ic(['lines', 'home', 'split'][i], 17) + '<span>' + n + '</span></button>').join('') +
        '</div>';
}

function chooseView(i) {
    pref.view = i;
    savePref();
    render();
}

function folderIcon(t) {
    return '<span class="folder tone' + (t.iconIdx % 4) + '">' + ic(['film', 'tv', 'layers', 'music'][t.iconIdx % 4], 23) + '</span>';
}

function stateBadge(t) {
    return '<span class="state s' + t.stateCode + '">' + ic(['sync', 'check', 'pause', 'clock', 'x'][t.stateCode], 15) + states[t.stateCode] + '</span>';
}

function statsText(t) {
    if (t.stateCode === 0) {
        if (t.scanning) return '发现 ' + (t.prog.discovered || 0) + ' · 处理 ' + (t.prog.done || 0);
        return (t.prog.done || 0) + ' / ' + (t.prog.total || 0) + ' · ' + Math.floor(t.pct) + '%';
    }
    if (t.lastError) return t.lastError;
    if (t.stats) return '成功 ' + (t.stats.success || 0) + ' · 跳过 ' + calcSkipped(t.stats) + ' · 失败 ' + (t.stats.failed || 0);
    return t.enabled ? '尚未运行' : '已停用';
}

function endpointHtml(t, isDst) {
    const isRemote = isDst
        ? (t.kind === 'sync' && (t.targetType === 'WEBDAV' || t.targetType === 'OPENLIST'))
        : (t.kind === 'strm');
    const title = isDst
        ? (t.targetType === 'OPENLIST' ? 'OpenList' : (t.targetType === 'WEBDAV' ? 'WebDAV' : '本地目标'))
        : (isRemote ? 'OpenList' : '本地源');
    const path = isDst ? t.dst : t.src;
    return '<div class="dest">' + ic(isRemote ? 'cloud' : 'disk', 19) + '<div><b>' + title + '</b><small title="' + esc(path) + '">' + esc(path) + '</small></div></div>';
}

function routeHtml(t) {
    return '<div class="route">' + endpointHtml(t, false) +
        '<div class="wire w' + t.stateCode + '"><svg viewBox="0 0 100 20" preserveAspectRatio="none" aria-hidden="true"><path d="M0 10H98" stroke-dasharray="3 4" stroke="currentColor" fill="none" stroke-width="1.6"/><path d="M91 5L98 10L91 15" stroke="currentColor" stroke-width="1.7" fill="none"/></svg><i></i></div>' +
        endpointHtml(t, true) + '</div>';
}

function actionBtn(t, wide = false) {
    const running = t.stateCode === 0;
    const label = running ? '查看日志' : '立即运行';
    const act = running ? 'openTaskLogModal(\'' + escJs(t.key) + '\')' : 'triggerOne(\'' + escJs(t.key) + '\')';
    return '<button class="' + (wide ? 'primary' : 'play icon') + '" title="' + label + '" aria-label="' + label + '" onclick="' + act + '">' + ic(running ? 'log' : 'play', 15) + (wide ? label : '') + '</button>';
}

function renderTaskList() {
    const tabsEl = $('.tabs');
    if (tabsEl) {
        if (tabsEl.children.length !== types.length + 1 || tabsEl.dataset.total !== String(allTasks.length)) {
            tabsEl.innerHTML = ['全部', ...types].map((label, i) => '<button type="button" class="' + (i === typeFilter ? 'on' : '') + '" onclick="typeFilter=' + i + ';renderTaskList()">' + label + (i === 0 ? '<span class="count">' + allTasks.length + '</span>' : '') + '</button>').join('');
            tabsEl.dataset.total = String(allTasks.length);
        } else {
            Array.from(tabsEl.children).forEach((el, i) => el.classList.toggle('on', i === typeFilter));
        }
    }
    const listBox = $('#list');
    if (!listBox) return;

    const filtered = allTasks.filter((t) => {
        if (typeFilter && typeFilter !== t.typeIdx + 1) return false;
        if (statusId >= 0 && statusId !== t.stateCode) return false;
        if (searchQ && !(t.name + ' ' + t.src + ' ' + t.dst).toLowerCase().includes(searchQ.toLowerCase())) return false;
        return true;
    });

    if (!filtered.length) {
        listBox.innerHTML = '<div class="empty">没有匹配的任务 <button onclick="resetFilters()">查看全部</button></div>';
        return;
    }

    if (pref.view === 0) {
        listBox.innerHTML = filtered.map((t) => {
            const bar = t.stateCode === 0
                ? '<div class="track"><div class="' + (t.scanning ? 'indet' : '') + '" style="' + (t.scanning ? '' : 'width:' + t.pct + '%') + '"></div></div>'
                : '';
            return (
                '<div class="row" tabindex="0" onclick="openEditByKey(\'' + escJs(t.key) + '\')">' +
                    '<div class="name">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + (t.kind === 'strm' ? '<span class="tag">STRM</span>' : '') + '</h3><div class="path"><span>' + esc(t.src) + '</span>' + ic('arr', 14) + '<span>' + esc(t.dst) + '</span></div></div></div>' +
                    '<div class="schedule">' + ic('clock', 16) + esc(t.schedText) + '</div>' +
                    '<div class="progress">' + stateBadge(t) + (t.stateCode === 0 ? bar : '<div><small>' + esc(statsText(t)) + '</small></div>') + '</div>' +
                    '<div class="act" onclick="event.stopPropagation()">' + actionBtn(t) + '<div class="relative">' + btn('more', '更多操作', 'taskMenu(this,\'' + escJs(t.key) + '\')') + '</div></div>' +
                '</div>'
            );
        }).join('');
        return;
    }

    if (pref.view === 1) {
        listBox.innerHTML = filtered.map((t) => {
            const bottomRight = t.stateCode === 0
                ? '<div class="track"><div class="' + (t.scanning ? 'indet' : '') + '" style="' + (t.scanning ? '' : 'width:' + t.pct + '%') + '"></div></div><small>' + esc(statsText(t)) + '</small>'
                : '<small title="' + esc(statsText(t)) + '">' + esc(statsText(t)) + '</small>';
            return (
                '<article class="transfer" tabindex="0" onclick="openDetailDrawer(\'' + escJs(t.key) + '\')">' +
                    '<div class="cardhead">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + '</h3><small>' + types[t.typeIdx] + ' · ' + esc(t.schedText) + '</small></div><div class="act" onclick="event.stopPropagation()">' + actionBtn(t) + '<div class="relative">' + btn('more', '更多操作', 'taskMenu(this,\'' + escJs(t.key) + '\')') + '</div></div></div>' +
                    routeHtml(t) +
                    '<div class="bottom">' + stateBadge(t) + bottomRight + '</div>' +
                '</article>'
            );
        }).join('');
        return;
    }

    // 分栏工作台
    if (!filtered.some((t) => t.key === selectedTaskKey)) selectedTaskKey = filtered[0].key;
    const cur = filtered.find((t) => t.key === selectedTaskKey) || filtered[0];
    listBox.innerHTML =
        '<aside class="rail">' +
            filtered.map((t) => '<button class="' + (t.key === cur.key ? 'picked' : '') + '" aria-pressed="' + (t.key === cur.key) + '" onclick="selectedTaskKey=\'' + escJs(t.key) + '\';renderTaskList()" onkeydown="moveRail(event,this)">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + '</h3>' + stateBadge(t) + '</div></button>').join('') +
        '</aside>' +
        '<section class="focus pane">' + inspectorHtml(cur) + '</section>';
}

function moveRail(e, el) {
    const nxt = ['ArrowDown', 'ArrowRight'].includes(e.key) ? el.nextElementSibling : ['ArrowUp', 'ArrowLeft'].includes(e.key) ? el.previousElementSibling : null;
    if (nxt) { e.preventDefault(); nxt.click(); }
}

function inspectorHtml(t) {
    const recent = allRunsCache.filter((r) => r.task_id === t.id).slice(0, 4);
    const dialColor = t.stateCode === 4 ? '#dc5361' : 'var(--blue)';
    const dialHtml = t.scanning
        ? '<div class="dial scanning" style="color:' + dialColor + '"><svg viewBox="0 0 110 110"><circle cx="55" cy="55" r="49" fill="none" stroke="var(--line)" stroke-width="6"/><circle class="arc" cx="55" cy="55" r="49" fill="none" stroke="currentColor" stroke-linecap="round" stroke-width="6" pathLength="100" stroke-dasharray="100" stroke-dashoffset="72"/></svg><strong class="dial-scan">扫描中</strong></div>'
        : '<div class="dial" style="color:' + dialColor + '"><svg viewBox="0 0 110 110"><circle cx="55" cy="55" r="49" fill="none" stroke="var(--line)" stroke-width="6"/><circle class="arc" cx="55" cy="55" r="49" fill="none" stroke="currentColor" stroke-linecap="round" stroke-width="6" pathLength="100" stroke-dasharray="100" stroke-dashoffset="' + (100 - Math.floor(t.pct)) + '"/></svg><strong>' + Math.floor(t.pct) + '<small>%</small></strong></div>';
    return (
        '<div class="inspector">' +
            '<div class="cardhead">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + '</h3><small>' + types[t.typeIdx] + (t.lastRunTime ? ' · 上次 ' + fmtTime(t.lastRunTime) : '') + '</small></div><div class="relative">' + btn('more', '更多操作', 'taskMenu(this,\'' + escJs(t.key) + '\')') + '</div></div>' +
            '<div class="measure">' +
                dialHtml +
                '<div>' + stateBadge(t) + '<div class="when">' + ic('clock', 15) + esc(t.schedText) + '</div><div class="when"><small>' + esc(statsText(t)) + '</small></div></div>' +
            '</div>' +
            routeHtml(t) +
            '<div class="detailButtons">' + actionBtn(t, true) + '<button onclick="openEditByKey(\'' + escJs(t.key) + '\')">' + ic('pencil', 16) + '编辑任务</button></div>' +
            '<h3>最近运行</h3>' +
            '<div class="history">' +
                (recent.length ? recent.map((r) => '<div><small>' + fmtTime(r.created_at) + '</small><span>' + esc(runStateLabel(r.state)) + '</span><small>' + esc(triggerLabel(r.trigger_source)) + '</small></div>').join('') : '<small>暂无运行记录</small>') +
            '</div>' +
        '</div>'
    );
}

function openDetailDrawer(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    selectedTaskKey = detailTaskKey = key;
    dialog('任务详情', inspectorHtml(t));
    modal.classList.add('detail-card');
}

function dialog(title, html) {
    modal.classList.remove('drawer', 'detail-card');
    document.querySelector('.menu')?.remove();
    modal.innerHTML = '<div class="flex"><h2>' + esc(title) + '</h2>' + btn('x', '关闭', 'modal.close()') + '</div>' + html;
    if (!modal.open) modal.showModal();
}

function showPanel(title, html) {
    panel.innerHTML = '<div class="flex"><h2>' + esc(title) + '</h2>' + btn('x', '关闭', 'panel.close()') + '</div>' + html;
    if (!panel.open) panel.showModal();
}

function renderSearchBox() {
    $('#searchbox').innerHTML = '<input type="search" id="find" placeholder="搜索任务或路径" value="' + esc(searchQ) + '" oninput="searchQ=this.value;renderTaskList()">';
    $('#find').focus();
}

function toggleSearch() {
    searching = !searching;
    searchQ = '';
    render();
}

function resetFilters() {
    searchQ = '';
    typeFilter = 0;
    statusId = -1;
    searching = false;
    render();
}

function openMenu(el, html) {
    const existing = $('.menu');
    if (existing) {
        const same = existing.parentElement === el.parentElement;
        existing.remove();
        if (same) return;
    }
    el.insertAdjacentHTML('afterend', '<div class="menu">' + html + '</div>');
    const m = $('.menu');
    if (m && m.getBoundingClientRect().bottom > innerHeight) m.style.cssText = 'top:auto;bottom:100%';
}

document.addEventListener('click', (e) => { if (!e.target.closest('.relative')) $('.menu')?.remove(); }, true);

function filterMenu(el) {
    openMenu(el, ['全部状态', ...states].map((s, j) => '<button onclick="statusId=' + (j - 1) + ';renderTaskList()">' + s + (j - 1 === statusId ? ic('check', 15) : '') + '</button>').join(''));
}

function taskMenu(el, key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    openMenu(
        el,
        '<button onclick="triggerOne(\'' + escJs(key) + '\')">立即运行</button>' +
            '<button onclick="toggleEnable(\'' + escJs(key) + '\')">' + (t.enabled ? '停用任务' : '启用任务') + '</button>' +
            '<button onclick="fullOverwrite(\'' + escJs(key) + '\')">全量覆盖</button>' +
            '<button onclick="openTaskLogModal(\'' + escJs(key) + '\')">实时日志</button>' +
            '<button onclick="openEditByKey(\'' + escJs(key) + '\')">编辑任务</button>' +
            '<button onclick="openEditByKey(\'' + escJs(key) + '\',true)">复制任务</button>' +
            '<button class="danger" onclick="confirmDelete(\'' + escJs(key) + '\')">删除任务</button>'
    );
}

async function triggerOne(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) + '/trigger' : '/api/strm/tasks/' + encodeURIComponent(t.id) + '/trigger';
    const res = await api(url, { method: 'POST' });
    toast(res.success ? '已加入执行队列：' + t.name : (res.error || '触发失败'));
    await refreshAll();
}

async function toggleEnable(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    let res;
    if (t.kind === 'sync') {
        res = await api('/api/tasks/' + encodeURIComponent(t.id), {
            method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: !t.enabled }),
        });
    } else {
        res = await api('/api/strm/tasks/' + encodeURIComponent(t.id) + '/toggle', { method: 'POST' });
    }
    toast(res.success ? (t.enabled ? '已停用' : '已启用') : (res.error || '操作失败'));
    await refreshAll();
}

async function fullOverwrite(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) + '/full-overwrite' : '/api/strm/tasks/' + encodeURIComponent(t.id) + '/full-overwrite';
    const res = await api(url, { method: 'POST' });
    toast(res.success ? '已触发全量覆盖' : (res.error || '触发失败'));
    await refreshAll();
}

async function openTaskLogModal(key) {
    const t = allTasks.find((x) => x.key === key);
    const id = t ? t.id : 'general';
    const res = await api('/api/logs?task_id=' + encodeURIComponent(id));
    const logs = res.logs || [];
    dialog(
        (t ? t.name : '全局') + ' · 日志',
        '<div class="log-box">' + (logs.length ? logs.map((l) => esc(l)).join('\n') : '暂无日志') + '</div>' +
            '<div class="foot"><button onclick="openTaskLogModal(\'' + escJs(key) + '\')">刷新</button><button class="primary" onclick="modal.close()">关闭</button></div>'
    );
}

function confirmDelete(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    dialog(
        '删除任务？',
        '<p>' + esc(t.name) + '</p><small>仅删除任务配置，保留本地与网盘文件。</small>' +
            '<div class="foot"><button onclick="modal.close()">取消</button><button class="danger" onclick="doDelete(\'' + escJs(key) + '\')">确认删除</button></div>'
    );
}

async function doDelete(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) : '/api/strm/tasks/' + encodeURIComponent(t.id);
    const res = await api(url, { method: 'DELETE' });
    modal.close();
    toast(res.success ? '任务已删除' : (res.error || '删除失败'));
    await refreshAll();
}

async function updates() {
    const res = await api('/api/runs?limit=6');
    const items = res.runs || [];
    dialog(
        '最近动态',
        (items.length
            ? items.map((r) => '<div class="log flex"><small>' + fmtTime(r.created_at) + '</small><span>' + esc(r.task_name || r.task_id) + '</span>' + esc(runStateLabel(r.state)) + '</div>').join('')
            : '<div class="empty-note">暂无最近运行</div>') +
            '<div class="foot"><button class="primary" onclick="go(3)">查看全部日志</button></div>'
    );
}

function openEditByKey(key, isCopy = false) {
    const t = allTasks.find((x) => x.key === key);
    if (t) openTaskEditor(t, isCopy);
}

// ==================== 新建 / 编辑任务弹窗 ====================
function openTaskEditor(taskObj = null, isCopy = false, forceKindIdx = null, preset = null) {
    const isEdit = Boolean(taskObj && !isCopy);
    let kindIdx = forceKindIdx !== null ? forceKindIdx : (taskObj ? taskObj.typeIdx : 0);
    const raw = Object.assign({}, (taskObj && taskObj.raw) || {}, preset || {});

    function drawForm() {
        const isStrm = kindIdx === 1;
        const stype = raw.schedule_type || 'CRON';
        const cronVal = raw.cron_expression || '0 2 * * *';
        const intervalVal = raw.interval || (isStrm ? 3600 : 300);
        const curTargetType = raw.target_type || 'LOCAL';
        const srcMode = isStrm ? 'openlist' : 'local';
        const dstMode = isStrm ? 'local' : (curTargetType === 'OPENLIST' ? 'openlist' : (curTargetType === 'WEBDAV' ? 'webdav' : 'local'));
        const dstTitle = curTargetType === 'OPENLIST' ? 'OpenList 远端目录 *' : (curTargetType === 'WEBDAV' ? 'WebDAV 远端目录 *' : '目标目录 *');
        const dstPh = curTargetType === 'OPENLIST' ? '/123网盘/备份' : (curTargetType === 'WEBDAV' ? '/backup/电影' : '/CloudDrive/电影');

        const commonBottom =
            '<div class="form-row-2">' +
                '<label>调度类型<div class="select"><select name="schedule_type" id="tf-stype"><option value="CRON" ' + (stype === 'CRON' ? 'selected' : '') + '>Cron 定时</option><option value="INTERVAL" ' + (stype === 'INTERVAL' ? 'selected' : '') + '>固定间隔</option></select>' + ic('down', 16) + '</div></label>' +
                '<label id="tf-cron-wrap" style="' + (stype === 'CRON' ? '' : 'display:none') + '">Cron 表达式<div class="picker"><input name="cron_expression" id="tf-cron" value="' + esc(cronVal) + '"><button type="button" onclick="pickCronPreset()">预设</button></div></label>' +
                '<label id="tf-int-wrap" style="' + (stype === 'INTERVAL' ? '' : 'display:none') + '">同步间隔 (秒)<input type="number" name="interval" value="' + Number(intervalVal) + '"></label>' +
            '</div>';

        const syncExtra =
            '<div class="storage">目标类型<div class="choose">' +
                '<button type="button" id="tt-local" class="' + (curTargetType === 'LOCAL' ? 'on' : '') + '" onclick="switchTaskTarget(\'LOCAL\')">本地 / 挂载盘</button>' +
                '<button type="button" id="tt-ol" class="' + (curTargetType === 'OPENLIST' ? 'on' : '') + '" onclick="switchTaskTarget(\'OPENLIST\')">' + ic('cloud', 15) + 'OpenList</button>' +
                '<button type="button" id="tt-dav" class="' + (curTargetType === 'WEBDAV' ? 'on' : '') + '" onclick="switchTaskTarget(\'WEBDAV\')">' + ic('cloud', 15) + 'WebDAV</button>' +
            '</div><input type="hidden" name="target_type" id="tf-tt" value="' + esc(curTargetType) + '"></div>' +
            '<label>源目录 *<div class="picker"><input required name="source_path" id="tf-src" value="' + esc(raw.source_path || '') + '" placeholder="/downloads/电影"><button type="button" onclick="openDirPicker(\'' + srcMode + '\', $(\'#tf-src\').value, v=>$(\'#tf-src\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            '<label id="tf-dst-label"><span id="tf-dst-title">' + dstTitle + '</span><div class="picker"><input required name="target_path" id="tf-dst" value="' + esc(raw.target_path || '') + '" placeholder="' + esc(dstPh) + '"><button type="button" id="tf-dst-pick" onclick="openDirPicker(\'' + dstMode + '\', $(\'#tf-dst\').value, v=>$(\'#tf-dst\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            commonBottom +
            '<details><summary>更多选项（挂载保护、写入方式、过滤、删除策略）</summary>' +
                '<div class="form-row-2">' +
                    '<label>写入方式<div class="select"><select name="copy_mode"><option value="COPY" ' + ((raw.copy_mode || 'COPY') === 'COPY' ? 'selected' : '') + '>复制文件</option><option value="HARDLINK" ' + (raw.copy_mode === 'HARDLINK' ? 'selected' : '') + '>硬链接</option><option value="SYMLINK" ' + (raw.copy_mode === 'SYMLINK' ? 'selected' : '') + '>软链接</option></select>' + ic('down', 16) + '</div></label>' +
                    '<label>线程数<div class="select"><select name="thread_count">' + [1, 2, 4, 8].map((n) => '<option value="' + n + '" ' + (Number(raw.thread_count || 1) === n ? 'selected' : '') + '>' + n + ' 线程</option>').join('') + '</select>' + ic('down', 16) + '</div></label>' +
                '</div>' +
                '<label class="chk-row"><span>目标是网络云盘（限速与重试优化）</span><input type="checkbox" name="is_slow_storage" ' + (raw.is_slow_storage ? 'checked' : '') + '></label>' +
                '<label class="chk-row"><span>启用挂载身份检查（防断挂误写）</span><input type="checkbox" name="require_mount_check" ' + (raw.require_mount_check ? 'checked' : '') + '></label>' +
                '<div class="form-row-2"><label>规则：不存在时同步<input type="checkbox" name="rule_not_exists" style="width:18px;margin-left:8px;" ' + ((raw.rule_not_exists ?? true) ? 'checked' : '') + '></label><label>规则：大小不同时同步<input type="checkbox" name="rule_size_diff" style="width:18px;margin-left:8px;" ' + (raw.rule_size_diff ? 'checked' : '') + '></label></div>' +
                '<label class="chk-row"><span>同步后延迟删除源文件</span><input type="checkbox" name="delete_source" ' + (raw.delete_source ? 'checked' : '') + '></label>' +
                '<label>删除延迟天数<input type="number" min="0" name="delete_delay_days" value="' + (raw.delete_delay_days ?? '') + '" placeholder="0 表示立即"></label>' +
            '</details>';

        const strmExtra =
            '<label>OpenList 远端目录 *<div class="picker"><input required name="source_dir" id="tf-src" value="' + esc(raw.source_dir || '') + '" placeholder="/123网盘/电影"><button type="button" onclick="openDirPicker(\'openlist\', $(\'#tf-src\').value, v=>$(\'#tf-src\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            '<label>本地 STRM 输出目录 *<div class="picker"><input required name="target_dir" id="tf-dst" value="' + esc(raw.target_dir || '') + '" placeholder="/media/strm/电影"><button type="button" onclick="openDirPicker(\'local\', $(\'#tf-dst\').value, v=>$(\'#tf-dst\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            commonBottom +
            '<details><summary>更多选项（生成模式与智能保护）</summary>' +
                '<label>STRM 模式<div class="select"><select name="mode"><option value="AlistURL" ' + ((raw.mode || 'AlistURL') === 'AlistURL' ? 'selected' : '') + '>OpenList URL</option><option value="RawURL" ' + (raw.mode === 'RawURL' ? 'selected' : '') + '>Raw URL</option><option value="AlistPath" ' + (raw.mode === 'AlistPath' ? 'selected' : '') + '>OpenList Path</option></select>' + ic('down', 16) + '</div></label>' +
                '<label class="chk-row"><span>同步字幕</span><input type="checkbox" name="subtitle" ' + (raw.subtitle ? 'checked' : '') + '></label>' +
                '<label class="chk-row"><span>同步图片</span><input type="checkbox" name="image" ' + (raw.image ? 'checked' : '') + '></label>' +
                '<label class="chk-row"><span>同步 NFO</span><input type="checkbox" name="nfo" ' + (raw.nfo ? 'checked' : '') + '></label>' +
                '<label class="chk-row"><span>反向删除本地多余文件</span><input type="checkbox" name="sync_local_delete" ' + (raw.sync_local_delete ? 'checked' : '') + '></label>' +
            '</details>';

        const typeSelect = isEdit
            ? ''
            : '<label>任务类型<div class="choose"><button type="button" class="' + (!isStrm ? 'on' : '') + '" id="tk-0">网盘备份</button><button type="button" class="' + (isStrm ? 'on' : '') + '" id="tk-1">STRM</button></div></label>';

        dialog(
            isEdit ? '编辑任务' : '新建任务',
            '<form id="task-form">' +
                typeSelect +
                '<label>任务名称 *<input required name="name" value="' + esc((raw.name || '') + (isCopy ? ' 副本' : '')) + '" placeholder="例如：电影库备份"></label>' +
                (isStrm ? strmExtra : syncExtra) +
                '<div class="foot"><button type="button" onclick="modal.close()">取消</button><button class="primary">' + (isEdit ? '保存更改' : '创建任务') + '</button></div>' +
            '</form>'
        );

        if (!isEdit) {
            $('#tk-0').onclick = () => { kindIdx = 0; drawForm(); };
            $('#tk-1').onclick = () => { kindIdx = 1; drawForm(); };
        }
        $('#tf-stype').onchange = (e) => {
            const cron = e.target.value === 'CRON';
            $('#tf-cron-wrap').style.display = cron ? '' : 'none';
            $('#tf-int-wrap').style.display = cron ? 'none' : '';
        };
        $('#task-form').onsubmit = (e) => submitTaskForm(e, isEdit ? taskObj : null, kindIdx);
    }
    drawForm();
}

function switchTaskTarget(tt) {
    $('#tf-tt').value = tt;
    $('#tt-local')?.classList.toggle('on', tt === 'LOCAL');
    $('#tt-ol')?.classList.toggle('on', tt === 'OPENLIST');
    $('#tt-dav')?.classList.toggle('on', tt === 'WEBDAV');
    const titleEl = $('#tf-dst-title');
    if (titleEl) {
        titleEl.textContent = tt === 'OPENLIST' ? 'OpenList 远端目录 *' : (tt === 'WEBDAV' ? 'WebDAV 远端目录 *' : '目标目录 *');
    }
    const dstInput = $('#tf-dst');
    if (dstInput) {
        dstInput.placeholder = tt === 'OPENLIST' ? '/123网盘/备份' : (tt === 'WEBDAV' ? '/backup/电影' : '/CloudDrive/电影');
    }
    const pick = $('#tf-dst-pick');
    const mode = tt === 'OPENLIST' ? 'openlist' : (tt === 'WEBDAV' ? 'webdav' : 'local');
    if (pick) pick.onclick = () => openDirPicker(mode, $('#tf-dst').value, (v) => { $('#tf-dst').value = v; });
    if (tt !== 'LOCAL') {
        const cm = document.querySelector('#task-form select[name="copy_mode"]');
        if (cm) cm.value = 'COPY';
    }
}

async function submitTaskForm(e, existingTask, kindIdx) {
    e.preventDefault();
    const f = e.target;
    const isStrm = kindIdx === 1;
    const stype = f.schedule_type.value;
    let payload;
    if (!isStrm) {
        payload = {
            name: f.name.value.trim(),
            source_path: f.source_path.value.trim(),
            target_path: f.target_path.value.trim(),
            target_type: f.target_type.value,
            schedule_type: stype,
            cron_expression: stype === 'CRON' ? f.cron_expression.value.trim() : null,
            interval: Number(f.interval?.value || 300),
            copy_mode: f.copy_mode ? f.copy_mode.value : 'COPY',
            thread_count: Number(f.thread_count?.value || 1),
            is_slow_storage: !!f.is_slow_storage?.checked,
            require_mount_check: !!f.require_mount_check?.checked,
            rule_not_exists: f.rule_not_exists ? !!f.rule_not_exists.checked : true,
            rule_size_diff: !!f.rule_size_diff?.checked,
            delete_source: !!f.delete_source?.checked,
            delete_delay_days: f.delete_delay_days && f.delete_delay_days.value !== '' ? Number(f.delete_delay_days.value) : null,
        };
    } else {
        payload = {
            name: f.name.value.trim(),
            source_dir: f.source_dir.value.trim(),
            target_dir: f.target_dir.value.trim(),
            schedule_type: stype,
            cron_expression: stype === 'CRON' ? f.cron_expression.value.trim() : null,
            interval: Number(f.interval?.value || 3600),
            mode: f.mode ? f.mode.value : 'AlistURL',
            subtitle: !!f.subtitle?.checked,
            image: !!f.image?.checked,
            nfo: !!f.nfo?.checked,
            sync_local_delete: !!f.sync_local_delete?.checked,
        };
    }

    const url = existingTask
        ? (isStrm ? '/api/strm/tasks/' + encodeURIComponent(existingTask.id) : '/api/tasks/' + encodeURIComponent(existingTask.id))
        : (isStrm ? '/api/strm/tasks' : '/api/tasks');
    const res = await api(url, {
        method: existingTask ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
    });
    if (!res.success) { toast(res.error || '保存失败'); return; }
    modal.close();
    toast(existingTask ? '更改已保存' : '任务已创建');
    await refreshAll();
}

async function pickCronPreset() {
    const res = await api('/api/cron/presets');
    const list = res.presets || [];
    showPanel(
        '选择 Cron 预设',
        list.map((p) => '<div class="toolRow" style="cursor:pointer" onclick="$(\'#tf-cron\').value=\'' + escJs(p.expression) + '\';panel.close()"><div><h3>' + esc(p.name) + '</h3><small>' + esc(p.description) + '</small></div><span class="mono">' + esc(p.expression) + '</span></div>').join('') +
            '<div class="foot"><button onclick="panel.close()">关闭</button></div>'
    );
}

// ==================== 统一目录浏览器弹窗 ====================
async function openDirPicker(mode, initialPath, onPick) {
    let cur = (initialPath || '/').trim() || '/';
    async function loadDir(p) {
        cur = p || '/';
        const endpoint = mode === 'openlist'
            ? '/api/openlist/browse?path=' + encodeURIComponent(cur)
            : (mode === 'webdav' ? '/api/webdav/directories?path=' + encodeURIComponent(cur) : '/api/directories?path=' + encodeURIComponent(cur));
        showPanel('选择目录', '<div class="empty-note">正在读取...</div>');
        const res = await api(endpoint);
        const dirs = mode === 'openlist'
            ? (res.items || []).filter((i) => i.is_dir).map((i) => ({ name: i.name, path: i.path }))
            : (res.directories || []);
        const actual = res.current_path || cur;
        const parent = res.parent_path;

        showPanel(
            '选择目录（' + (mode === 'openlist' ? 'OpenList' : mode === 'webdav' ? 'WebDAV' : '本地') + '）',
            '<div class="crumb"><span class="mono" style="flex:1">' + esc(actual) + '</span>' + (parent ? '<button id="dp-up">上一级</button>' : '') + '</div>' +
                '<div class="tree">' +
                (res.error ? '<div class="empty">' + esc(res.error) + '</div>' : (dirs.length ? dirs.map((d, idx) => '<button data-idx="' + idx + '">' + ic('dir') + esc(d.name) + '</button>').join('') : '<div class="empty">没有子目录</div>')) +
                '</div>' +
                '<div class="foot"><button onclick="panel.close()">取消</button><button class="primary" id="dp-ok">选择此目录</button></div>'
        );
        if (parent && $('#dp-up')) $('#dp-up').onclick = () => loadDir(parent);
        panel.querySelectorAll('.tree button').forEach((b) => {
            const idx = Number(b.dataset.idx);
            b.onclick = () => loadDir(dirs[idx].path);
        });
        $('#dp-ok').onclick = () => { onPick(actual); panel.close(); };
    }
    await loadDir(cur);
}

// ==================== Ctrl+K 快速命令面板 ====================
function commands() {
    const rows = [
        ['plus', '新建任务', () => { go(0); openTaskEditor(null); }],
        ['cloud', 'OpenList 连接中心', () => go(1)],
        ['layers', '打开工具箱', () => go(2)],
        ['log', '运行日志与记录', () => go(3)],
        ['gear', '外观风格（4 套主题）', theme],
        ...viewNames.map((n, i) => [['lines', 'home', 'split'][i], '切换布局：' + n, () => { page = 0; chooseView(i); }]),
        ...allTasks.map((t) => ['dir', t.name, () => { page = 0; selectedTaskKey = t.key; pref.view = 2; savePref(); render(); }]),
    ];
    dialog('快速操作', '<input placeholder="搜索任务或操作" aria-label="搜索任务或操作" id="cmd"><div id="results"></div>');
    const input = $('#cmd');
    const box = $('#results');
    let results = [];
    let pos = 0;

    function refresh() {
        const kw = input.value.trim().toLowerCase();
        results = rows.filter((r) => r[1].toLowerCase().includes(kw));
        pos = 0;
        box.innerHTML = results.map(([k, n], i) => '<button class="' + (!i ? 'current' : '') + '">' + ic(k, 17) + esc(n) + '</button>').join('') || '<div class="empty">没有匹配结果</div>';
        Array.from(box.children).forEach((b, i) => {
            b.onclick = () => { if (results[i]) { modal.close(); results[i][2](); } };
        });
    }
    input.oninput = refresh;
    input.onkeydown = (e) => {
        if (!results.length) return;
        if (e.key === 'Enter') { e.preventDefault(); box.children[pos].click(); }
        if (['ArrowUp', 'ArrowDown'].includes(e.key)) {
            e.preventDefault();
            box.children[pos].classList.remove('current');
            pos = (pos + results.length + (e.key === 'ArrowUp' ? -1 : 1)) % results.length;
            box.children[pos].classList.add('current');
            box.children[pos].scrollIntoView({ block: 'nearest' });
        }
    };
    refresh();
    input.focus();
}

document.onkeydown = (e) => {
    if (panel.open) { if (e.key === 'Escape') panel.close(); return; }
    if (modal.open) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); commands(); return; }
    if (page !== 0) return;
    if (e.key === 'Escape') {
        if ($('.menu')) $('.menu').remove();
        else if (searching) toggleSearch();
    }
    if (e.key === '/' && !e.target.matches('input,select,textarea')) {
        e.preventDefault();
        if (!searching) toggleSearch();
        $('#find')?.focus();
    }
};

modal.onclose = () => { modal.innerHTML = ''; modal.classList.remove('drawer', 'detail-card'); };
modal.onclick = (e) => { if (e.target === modal) modal.close(); };
panel.onclick = (e) => { if (e.target === panel) panel.close(); };

(async function boot() {
    render();
    await Promise.all([refreshAll(), refreshOpenListMeta()]);
    render();
    setInterval(() => refreshAll(true), 3500);
})();
