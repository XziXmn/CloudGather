// CloudGather V4 · OpenList 连接中心、工具箱、运行日志与系统设置页

let olBrowsePath = '/';
let olBrowseItems = [];
let olAuthMode = 'token';
let olFilterText = '';
let logSubTab = 'runs'; // runs | logs | history
let logTaskFilter = 'general';
let logRunTaskFilter = '';
let logRunStateFilter = '';
let logHideEmptyRuns = true;
let logHistTaskFilter = '';
let logAutoRefresh = false;
let logTextSearch = '';
let logSearch = '';
let runsCache = [];
let fileLogsCache = [];
let fileHistoryCache = [];
let backupsCache = [];

// ==================== 页面 1：OpenList 专属连接中心 ====================
function renderOpenListPage() {
    const badgeCls = olState.connected ? 'ok' : (olState.error ? 'err' : '');
    const badgeText = olState.connected
        ? ('已连接' + (typeof olState.latency_ms === 'number' ? ' · ' + olState.latency_ms + 'ms' : ''))
        : (olState.configured ? (olState.error ? '连接异常' : '待验证') : '未配置');

    const urlVal = olState.url || '';
    const tokenPh = olState.has_token ? '已保存，留空保持不变' : '粘贴原始令牌，无需加 Bearer';
    const pwdPh = olState.has_password ? '已保存，留空保持不变' : '输入密码';

    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head">' +
                '<div class="flex" style="gap:12px;"><h1>OpenList</h1><span class="pill-tag ' + badgeCls + '">' + esc(badgeText) + '</span></div>' +
                '<div class="tools">' +
                    '<button onclick="browseOpenList(olBrowsePath, true)">' + ic('sync', 16) + '刷新目录</button>' +
                    '<button onclick="openTaskEditor(null, false, 0, { target_type: \'OPENLIST\', target_path: olBrowsePath || \'/\' })">' + ic('cloud', 16) + '新建直传备份</button>' +
                    '<button class="primary" onclick="openTaskEditor(null, false, 1, { source_dir: olBrowsePath || \'/\' })">' + ic('plus', 17) + '新建 STRM</button>' +
                '</div>' +
            '</div>' +
            '<div class="ol-grid">' +
                '<div class="panel-box">' +
                    '<div class="flex" style="margin-bottom:8px;">' +
                        '<h3>连接设置</h3>' +
                        '<div class="choose" style="margin:0; width:168px;">' +
                            '<button type="button" class="' + (olAuthMode === 'token' ? 'on' : '') + '" onclick="switchOlAuth(\'token\')">令牌</button>' +
                            '<button type="button" class="' + (olAuthMode === 'password' ? 'on' : '') + '" onclick="switchOlAuth(\'password\')">账号密码</button>' +
                        '</div>' +
                    '</div>' +
                    '<label>服务器地址 *<input id="ol-url" value="' + esc(urlVal) + '" placeholder="http://192.168.1.100:5244"></label>' +
                    '<div id="ol-token-box" style="' + (olAuthMode === 'token' ? '' : 'display:none') + '">' +
                        '<label>访问令牌（设置 → 其他）<div class="picker"><input id="ol-token" type="password" placeholder="' + esc(tokenPh) + '"><button type="button" onclick="toggleOlSecret()" title="显示/隐藏">' + ic('eye', 16) + '</button></div></label>' +
                    '</div>' +
                    '<div id="ol-pwd-box" style="' + (olAuthMode === 'password' ? '' : 'display:none') + '">' +
                        '<label>用户名<input id="ol-user" value="' + esc(olState.username || '') + '" placeholder="admin"></label>' +
                        '<label>密码<input id="ol-pwd" type="password" placeholder="' + esc(pwdPh) + '"></label>' +
                    '</div>' +
                    '<details><summary>高级选项（STRM 公共地址）</summary>' +
                        '<label>公共访问地址<input id="ol-pub" value="' + esc(olState.public_url || '') + '" placeholder="https://pan.example.com"></label>' +
                    '</details>' +
                    '<div id="ol-test-hint" class="muted" style="margin-top:14px;">' + (olState.user && olState.user.username ? '当前用户：' + esc(olState.user.username) : (olState.error ? esc(olState.error) : '填好地址与令牌后先测试或直接保存')) + '</div>' +
                    '<div class="foot" style="margin-top:18px;">' +
                        '<button type="button" style="border:1px solid var(--line);" onclick="testOpenListForm()">测试连接</button>' +
                        '<button type="button" class="primary" onclick="saveOpenListForm()">保存并连接</button>' +
                    '</div>' +
                '</div>' +
                '<div class="panel-box">' +
                    '<div class="flex" style="gap:10px; flex-wrap:wrap; margin-bottom:14px;">' +
                        '<div id="ol-crumb-bar" class="crumb" style="margin:0; border:0; padding:0; flex:1;"></div>' +
                        '<div class="tools">' +
                            (olBrowsePath && olBrowsePath !== '/' ? '<button type="button" onclick="olGoParent()" title="返回上一级">上一级</button>' : '') +
                            (olState.connected && olBrowsePath && olBrowsePath !== '/' ? '<button type="button" onclick="olMkdirPrompt()" title="新建文件夹">' + ic('folderPlus', 16) + '新建</button>' : '') +
                            '<input id="ol-filter-input" value="' + esc(olFilterText) + '" placeholder="筛选目录" style="margin:0; width:140px; padding:7px 10px;" oninput="olFilterText=this.value; renderOpenListEntries()">' +
                            '<button type="button" onclick="copyText(olBrowsePath)" title="复制当前路径">' + ic('copy', 16) + '</button>' +
                        '</div>' +
                    '</div>' +
                    '<div id="ol-entries-meta" class="muted" style="font-size:12.5px;margin-bottom:10px;"></div>' +
                    '<div id="ol-entries-box"></div>' +
                '</div>' +
            '</div>' +
        '</section>';

    renderOpenListCrumb();
    renderOpenListEntries();
}

function switchOlAuth(mode) {
    olAuthMode = mode === 'password' ? 'password' : 'token';
    renderOpenListPage();
}

function toggleOlSecret() {
    const el = $('#ol-token');
    if (el) el.type = el.type === 'password' ? 'text' : 'password';
}

function readOpenListForm() {
    return {
        url: ($('#ol-url')?.value || '').trim(),
        token: ($('#ol-token')?.value || '').trim(),
        username: ($('#ol-user')?.value || '').trim(),
        password: ($('#ol-pwd')?.value || '').trim(),
        public_url: ($('#ol-pub')?.value || '').trim(),
    };
}

async function testOpenListForm() {
    const form = readOpenListForm();
    if (!form.url) { toast('请填写 OpenList 地址'); return; }
    const hint = $('#ol-test-hint');
    if (hint) hint.textContent = '正在测试连接...';
    const res = await api('/api/settings/openlist/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(form),
    });
    if (res.success) {
        const who = res.user && res.user.username ? ' · ' + res.user.username : '';
        const ms = typeof res.latency_ms === 'number' ? ' · ' + res.latency_ms + 'ms' : '';
        if (hint) hint.textContent = '连接成功' + who + ms;
        toast('OpenList 连接成功' + who);
    } else {
        if (hint) hint.textContent = '失败：' + (res.error || '未知错误');
        toast(res.error || '连接失败');
    }
}

async function saveOpenListForm() {
    const form = readOpenListForm();
    const res = await api('/api/settings/openlist', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(form),
    });
    if (!res.success) { toast(res.error || '保存失败'); return; }
    toast('OpenList 配置已保存');
    await refreshOpenListMeta();
    await browseOpenList('/', true);
}

async function browseOpenList(path = '/', refresh = false) {
    olBrowsePath = path || '/';
    olFilterText = '';
    const box = $('#ol-entries-box');
    if (box) box.innerHTML = '<div class="empty-note">正在读取目录...</div>';
    const res = await api('/api/openlist/browse?path=' + encodeURIComponent(olBrowsePath) + (refresh ? '&refresh=true' : ''));
    if (res.configured === false) {
        olBrowseItems = [];
        olState.configured = false;
        olState.connected = false;
    } else if (res.connected) {
        olBrowseItems = res.items || [];
        olState.configured = true;
        olState.connected = true;
        olState.latency_ms = res.latency_ms;
        olState.error = '';
    } else {
        olBrowseItems = [];
        olState.configured = true;
        olState.connected = false;
        olState.error = res.error || '读取失败';
    }
    if (page === 1) renderOpenListPage();
}

function renderOpenListCrumb() {
    const bar = $('#ol-crumb-bar');
    if (!bar) return;
    const parts = (olBrowsePath || '/').split('/').filter(Boolean);
    const segs = ['<button onclick="browseOpenList(\'/\')">根目录</button>'];
    let acc = '';
    parts.forEach((p) => {
        acc += '/' + p;
        const target = acc;
        segs.push('/<button onclick="browseOpenList(\'' + escJs(target) + '\')">' + esc(p) + '</button>');
    });
    bar.innerHTML = segs.join('');
}

function olGoParent() {
    const parts = (olBrowsePath || '/').split('/').filter(Boolean);
    parts.pop();
    browseOpenList(parts.length ? '/' + parts.join('/') : '/');
}

async function olMkdirPrompt() {
    const name = prompt('在 ' + olBrowsePath + ' 下新建文件夹名称：');
    const clean = (name || '').trim();
    if (!clean) return;
    if (clean.includes('/') || clean.includes('\\') || clean === '..') {
        toast('文件夹名称不能包含斜杠或 ..');
        return;
    }
    const target = (olBrowsePath === '/' ? '' : olBrowsePath.replace(/\/$/, '')) + '/' + clean;
    const res = await api('/api/openlist/mkdir', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: target }),
    });
    if (!res.success) { toast(res.error || '创建失败'); return; }
    toast('已创建目录：' + clean);
    await browseOpenList(olBrowsePath, true);
}

function renderOpenListEntries() {
    const box = $('#ol-entries-box');
    const meta = $('#ol-entries-meta');
    if (!box) return;
    if (!olState.configured) {
        if (meta) meta.textContent = '';
        box.innerHTML = '<div class="empty-note">尚未配置 OpenList，请在左侧填入服务器地址与令牌后保存。</div>';
        return;
    }
    if (!olState.connected) {
        if (meta) meta.textContent = '';
        box.innerHTML = '<div class="empty-note">无法读取目录：' + esc(olState.error || '请检查地址或令牌') + '</div>';
        return;
    }
    const kw = (olFilterText || '').trim().toLowerCase();
    const list = olBrowseItems.filter((it) => !kw || (it.name || '').toLowerCase().includes(kw));
    const dirCount = list.filter((i) => i.is_dir).length;
    const fileCount = list.length - dirCount;
    if (meta) {
        meta.textContent = '共 ' + dirCount + ' 个目录 · ' + fileCount + ' 个文件' + (kw ? '（已筛选）' : '');
    }
    if (!list.length) {
        box.innerHTML = '<div class="empty-note">当前目录为空或没有匹配项</div>';
        return;
    }
    if (olBrowsePath === '/' && list.every((i) => i.is_dir)) {
        box.innerHTML =
            '<div class="mount-grid">' +
            list
                .map(
                    (it, idx) =>
                        '<button class="mount-card" onclick="browseOpenList(\'' +
                        escJs(it.path) +
                        '\')">' +
                        '<span class="folder tone' +
                        (idx % 4) +
                        '">' +
                        ic('cloud', 21) +
                        '</span>' +
                        '<div class="info"><div style="font-weight:600">' +
                        esc(it.name) +
                        '</div><small>' +
                        esc(it.path) +
                        '</small></div>' +
                        '</button>'
                )
                .join('') +
            '</div>';
        return;
    }
    box.innerHTML = list
        .map(
            (it) =>
                '<div class="toolRow">' +
                '<span class="folder tone' +
                (it.is_dir ? 0 : 2) +
                '" style="width:38px;height:38px">' +
                ic(it.is_dir ? 'dir' : 'film', 18) +
                '</span>' +
                '<div>' +
                (it.is_dir
                    ? '<h3 style="cursor:pointer" onclick="browseOpenList(\'' + escJs(it.path) + '\')">' + esc(it.name) + '</h3>'
                    : '<h3>' + esc(it.name) + '</h3>') +
                '<small>' +
                (it.is_dir ? '目录' : fmtBytes(it.size)) +
                (it.modified ? ' · ' + fmtTime(it.modified) : '') +
                '</small>' +
                '</div>' +
                (it.is_dir
                    ? '<button type="button" onclick="openTaskEditor(null, false, 0, { target_type: \'OPENLIST\', target_path: \'' + escJs(it.path) + '\' })">设为备份目标</button>'
                    : '') +
                '<button type="button" onclick="copyText(\'' +
                escJs(it.path) +
                '\')">复制路径</button>' +
                '</div>'
        )
        .join('');
}

// ==================== 页面 2：工具箱（清理复核、Bot、备份、健康） ====================
async function renderToolboxPage() {
    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head"><h1>工具箱</h1><small>安全清理、Bot 授权、在线备份与存储健康</small></div>' +
            '<div class="hub">' +
                '<button onclick="go(1)"><span class="folder tone0">' + ic('cloud', 23) + '</span><b>OpenList 网关</b><small id="hub-ol">' + (olState.connected ? '已连接 · ' + (olState.latency_ms ?? '-') + 'ms' : '前往配置') + '</small></button>' +
                '<button onclick="openCleanupDialog()"><span class="folder tone2">' + ic('shield', 23) + '</span><b>清理队列复核</b><small id="hub-del">正在统计...</small></button>' +
                '<button onclick="openBotDialog()"><span class="folder tone1">' + ic('robot', 23) + '</span><b>智能 Bot 接入</b><small id="hub-bot">正在统计...</small></button>' +
            '</div>' +
            '<div class="sec-head" style="margin-bottom:10px;"><h2>配置与数据库备份</h2>' +
                '<div class="tools">' +
                    '<input id="bk-note" placeholder="备份备注（可选）" style="margin:0;width:190px;padding:7px 10px;">' +
                    '<button class="primary" onclick="createBackupNow()">立即备份</button>' +
                '</div>' +
            '</div>' +
            '<div id="bk-list"></div>' +
            '<h2 style="margin-top:34px; margin-bottom:12px;">存储健康与主机资源</h2>' +
            '<div id="health-box"></div>' +
            '<div class="panel-box" style="margin-top:26px;">' +
                '<div class="flex" style="flex-wrap:wrap;gap:12px;">' +
                    '<div><h3>运维与诊断</h3><small>导出不含密码与令牌的脱敏 JSON 快照，方便排查问题或反馈 Bug</small></div>' +
                    '<div class="tools">' +
                        '<button type="button" onclick="refreshAll().then(()=>renderToolboxPage())">' + ic('sync', 15) + '刷新全站状态</button>' +
                        '<button type="button" onclick="exportDiagnostics()">' + ic('download', 15) + '导出脱敏诊断</button>' +
                    '</div>' +
                '</div>' +
            '</div>' +
        '</section>';

    await Promise.all([loadBackupsList(), loadHealthBox(), loadToolboxBadges()]);
}

async function loadToolboxBadges() {
    const [delRes, botRes] = await Promise.all([api('/api/deletions/preview'), api('/api/settings/bot')]);
    const delEl = $('#hub-del');
    if (delEl && delRes && delRes.summary) {
        const s = delRes.summary;
        delEl.textContent = '待复核 ' + (s.total || 0) + ' · 可清理 ' + (s.allow || 0);
    }
    const botEl = $('#hub-bot');
    if (botEl && botRes && botRes.success) {
        const count = (botRes.principals || []).length;
        botEl.textContent = (botRes.enabled ? '已开启' : '已关闭') + ' · ' + count + ' 个凭据';
    }
}

async function exportDiagnostics() {
    const payload = {
        exported_at: new Date().toISOString(),
        version: statusData.version || '-',
        is_docker: !!statusData.is_docker,
        running: !!statusData.running,
        system: statusData.system || {},
        execution_pool: statusData.execution_pool || {},
        storage_health: statusData.storage_health || [],
        openlist: { configured: olState.configured, connected: olState.connected, url: olState.url, latency_ms: olState.latency_ms, error: olState.error },
        tasks: allTasks.map((t) => ({
            id: t.id, name: t.name, kind: t.kind, target_type: t.targetType,
            enabled: t.enabled, state: states[t.stateCode], schedule: t.schedRaw,
            src: t.src, dst: t.dst, last_run_time: t.lastRunTime, stats: t.stats, last_error: t.lastError,
        })),
        recent_runs: allRunsCache.slice(0, 20),
    };
    const blob = new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'cloudgather-diagnostics-' + new Date().toISOString().slice(0, 10) + '.json';
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    toast('已导出脱敏诊断文件');
}

async function loadBackupsList() {
    const box = $('#bk-list');
    if (!box) return;
    const res = await api('/api/backups');
    backupsCache = res.items || [];
    if (!backupsCache.length) {
        box.innerHTML = '<div class="empty-note">暂无备份快照</div>';
        return;
    }
    box.innerHTML = backupsCache
        .map(
            (b) =>
                '<div class="toolRow">' +
                '<span class="folder tone0" style="width:40px;height:40px">' + ic('database', 19) + '</span>' +
                '<div><h3>' + esc(b.backup_id) + '</h3><small>' + fmtTime(b.created_at) + ' · v' + esc(b.app_version || '-') + ' · Schema v' + esc(b.schema_version) + ' · ' + fmtBytes(b.total_size || 0) + (b.note ? ' · ' + esc(b.note) : '') + '</small></div>' +
                '<button onclick="verifyBackupId(\'' + escJs(b.backup_id) + '\')">校验</button>' +
                '<button onclick="restoreBackupId(\'' + escJs(b.backup_id) + '\')">恢复</button>' +
                '</div>'
        )
        .join('');
}

async function createBackupNow() {
    const note = ($('#bk-note')?.value || '').trim();
    const res = await api('/api/backups', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ note }),
    });
    if (!res.success) { toast(res.error || '备份失败'); return; }
    if ($('#bk-note')) $('#bk-note').value = '';
    toast('已创建在线备份：' + (res.backup?.backup_id || ''));
    loadBackupsList();
}

async function verifyBackupId(id) {
    const res = await api('/api/backups/' + encodeURIComponent(id) + '/verify', { method: 'POST' });
    if (!res.success) { toast(res.error || '校验失败'); return; }
    const r = res.result || {};
    toast(r.valid ? '校验通过（' + (r.checked_files || 0) + ' 个文件）' : '校验失败：' + (r.errors || []).join('；'));
}

function restoreBackupId(id) {
    dialog(
        '恢复备份？',
        '<p class="mono">' + esc(id) + '</p><small>恢复前会自动创建 pre-restore 安全快照，存在排队或运行中任务时将拒绝恢复。</small>' +
            '<div class="foot"><button onclick="modal.close()">取消</button><button class="danger" onclick="confirmRestore(\'' + escJs(id) + '\')">确认恢复</button></div>'
    );
}

async function confirmRestore(id) {
    const res = await api('/api/backups/' + encodeURIComponent(id) + '/restore', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ confirm: true }),
    });
    if (!res.success) { toast(res.error || '恢复失败'); return; }
    modal.close();
    toast('恢复成功，已重载配置');
    await refreshAll();
    if (page === 2) loadBackupsList();
}

async function loadHealthBox() {
    const box = $('#health-box');
    if (!box) return;
    const sys = statusData.system || {};
    const pool = statusData.execution_pool || {};
    const health = statusData.storage_health || [];
    const meterCls = (pct) => pct >= 85 ? 'err' : (pct >= 70 ? 'warn' : '');
    const cpuPct = Math.round(sys.cpu_percent || 0);
    const memPct = Math.round(sys.memory_percent || 0);
    const diskPct = Math.round(sys.disk_percent || 0);
    const activeW = Number(pool.active_count || 0);
    const maxW = Math.max(1, Number(pool.max_workers || 2));
    const poolPct = Math.min(100, Math.round((activeW / maxW) * 100));

    const kvs =
        '<div class="kv-grid">' +
        '<div class="kv-item"><small>CPU 占用</small><strong>' + cpuPct + '%</strong><div class="meter"><i class="' + meterCls(cpuPct) + '" style="width:' + cpuPct + '%"></i></div></div>' +
        '<div class="kv-item"><small>内存 · ' + fmtBytes(sys.memory_used) + ' / ' + fmtBytes(sys.memory_total) + '</small><strong>' + memPct + '%</strong><div class="meter"><i class="' + meterCls(memPct) + '" style="width:' + memPct + '%"></i></div></div>' +
        '<div class="kv-item"><small>磁盘 · 可用 ' + fmtBytes(sys.disk_free) + '</small><strong>' + diskPct + '%</strong><div class="meter"><i class="' + meterCls(diskPct) + '" style="width:' + diskPct + '%"></i></div></div>' +
        '<div class="kv-item"><small>执行池槽位</small><strong>' + activeW + ' / ' + maxW + '</strong><div class="meter"><i style="width:' + poolPct + '%"></i></div></div>' +
        '</div>';
    const listHtml = health.length
        ? health
              .map(
                  (h) =>
                      '<div class="toolRow"><div><h3>' +
                      esc(h.storage_id || h.path || '-') +
                      '</h3><small>' +
                      esc(h.message || '正常') +
                      (h.failures ? ' · 连续失败 ' + h.failures + ' 次' : '') +
                      '</small></div><span class="pill-tag ' +
                      (h.state === 'HEALTHY' ? 'ok' : 'err') +
                      '">' +
                      esc(h.state || 'HEALTHY') +
                      '</span></div>'
              )
              .join('')
        : '<div class="empty-note">暂无挂载探测记录</div>';
    box.innerHTML = kvs + listHtml;
}

let cleanupTaskFilter = '';

async function openCleanupDialog() {
    dialog('清理队列预览与复核', '<div class="empty-note">正在加载...</div>');
    const url = '/api/deletions/preview' + (cleanupTaskFilter ? '?task_id=' + encodeURIComponent(cleanupTaskFilter) : '');
    const res = await api(url);
    if (!res.success) {
        dialog('清理队列预览与复核', '<div class="empty-note">' + esc(res.error || '加载失败') + '</div>');
        return;
    }
    const sum = res.summary || {};
    const items = res.items || [];
    const decisionMap = {
        ALLOW: ['ok', '可清理'],
        DEFER: ['run', '未到期'],
        KEEP: ['warn', '保留'],
        INVALIDATE: ['', '已失效'],
    };
    const taskOpts = [
        '<option value="" ' + (!cleanupTaskFilter ? 'selected' : '') + '>全部任务</option>',
        ...allTasks.filter((t) => t.kind === 'sync').map((t) => '<option value="' + esc(t.id) + '" ' + (cleanupTaskFilter === t.id ? 'selected' : '') + '>' + esc(t.name) + '</option>'),
    ].join('');
    const rows = items.length
        ? '<div class="table-wrap"><table class="data-table"><thead><tr><th>源文件</th><th>结论</th><th>原因</th><th></th></tr></thead><tbody>' +
          items
              .map(
                  (it) => {
                      const [dc, dl] = decisionMap[it.decision] || ['', it.decision];
                      return '<tr><td class="mono" style="font-size:12px">' +
                          esc(it.source_path) +
                          (it.task_name ? '<br><small>' + esc(it.task_name) + '</small>' : '') +
                          '</td><td><span class="pill-tag ' + dc + '">' +
                          esc(dl) +
                          '</span></td><td><small>' +
                          esc(it.reason || '-') +
                          '</small></td><td>' +
                          (it.record_id ? '<button onclick="dismissDel(' + Number(it.record_id) + ')">忽略</button>' : '') +
                          '</td></tr>';
                  }
              )
              .join('') +
          '</tbody></table></div>'
        : '<div class="empty-note">当前没有待复核清理记录</div>';

    dialog(
        '清理队列预览与复核',
        '<div class="flex" style="gap:10px;flex-wrap:wrap;margin-top:12px;">' +
            '<div class="hint" style="margin:0;flex:1;">' + ic('shield', 18) + (res.enable_verified_delete ? '自动清源总开关已开启' : '自动清源总开关已关闭（仅预览）') + '</div>' +
            '<div class="select" style="width:170px;"><select onchange="cleanupTaskFilter=this.value;openCleanupDialog()" style="margin:0;">' + taskOpts + '</select>' + ic('down', 15) + '</div>' +
        '</div>' +
        '<div class="kv-grid">' +
            '<div class="kv-item"><small>可清理</small><strong>' + (sum.allow || 0) + '</strong></div>' +
            '<div class="kv-item"><small>未到期</small><strong>' + (sum.defer || 0) + '</strong></div>' +
            '<div class="kv-item"><small>保留</small><strong>' + (sum.keep || 0) + '</strong></div>' +
            '<div class="kv-item"><small>遗留冻结</small><strong>' + (sum.legacy_frozen || 0) + '</strong></div>' +
        '</div>' +
        rows +
        '<div class="foot"><button onclick="modal.close()">关闭</button><button class="primary" onclick="runVerifiedDel()">执行已通过复核清理</button></div>'
    );
}

async function dismissDel(id) {
    const res = await api('/api/deletions/' + id + '/dismiss', { method: 'POST' });
    if (res.success) { toast('已忽略该记录'); openCleanupDialog(); }
    else toast(res.error || '操作失败');
}

async function runVerifiedDel() {
    const res = await api('/api/deletions/execute', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}',
    });
    if (!res.success) { toast(res.error || '执行失败'); return; }
    const s = res.stats || {};
    toast('已复核 ' + (s.checked || 0) + ' 条，删除 ' + (s.deleted || 0) + ' 个');
    openCleanupDialog();
}

async function openBotDialog(newToken = null) {
    const res = await api('/api/settings/bot');
    if (!res.success) { toast(res.error || '读取失败'); return; }
    const principals = res.principals || [];
    const tokenBanner = newToken
        ? '<div class="hint" style="justify-content:space-between;"><span>新凭据（仅显示一次）：<b class="mono">' + esc(newToken) + '</b></span><button type="button" onclick="copyText(\'' + escJs(newToken) + '\')">复制</button></div>'
        : '';

    const pRows = principals.length
        ? principals
              .map(
                  (p) =>
                      '<div class="toolRow"><div><h3>' +
                      esc(p.name) +
                      ' <small class="mono">' +
                      esc(p.token_prefix || '') +
                      '</small></h3><small>' +
                      esc((p.scopes || []).join(', ')) +
                      ' · 任务 ' +
                      esc((p.allowed_task_ids || ['*']).join(',')) +
                      '</small></div>' +
                      (p.revoked ? '<span class="pill-tag err">已撤销</span>' : '<button onclick="botAct(\'' + escJs(p.id) + '\',\'rotate\')">轮换</button><button onclick="botAct(\'' + escJs(p.id) + '\',\'revoke\')">撤销</button>') +
                      '<button class="danger" onclick="botDel(\'' + escJs(p.id) + '\')">删除</button></div>'
              )
              .join('')
        : '<div class="empty-note">尚未创建 Bot 凭据</div>';

    dialog(
        '智能 Bot 接入',
        '<div class="log flex"><span>启用 Bot 接口</span>' + switchBtnHtml('', res.enabled, 'saveBotFlags(' + !res.enabled + ',' + !!res.write_enabled + ')', '启用 Bot 接口') + '</div>' +
            '<div class="log flex"><span>允许启动非破坏性任务</span>' + switchBtnHtml('', res.write_enabled, 'saveBotFlags(' + !!res.enabled + ',' + !res.write_enabled + ')', '允许启动非破坏性任务') + '</div>' +
            tokenBanner +
            '<div class="form-row-2" style="margin-top:14px;">' +
                '<label style="margin:0">凭据名称<input id="bot-name" placeholder="例如：影音助手"></label>' +
                '<label style="margin:0">授权任务 ID<input id="bot-tasks" value="*" placeholder="* 或逗号分隔"></label>' +
            '</div>' +
            '<label class="chk-row"><span>授予运行权限 (runs:start)</span><input type="checkbox" id="bot-write"></label>' +
            '<div class="foot" style="margin-top:14px;"><button type="button" onclick="openBotAudit()">审计日志</button><button type="button" class="primary" onclick="createBotKey()">创建凭据</button></div>' +
            '<div style="margin-top:14px;">' + pRows + '</div>'
    );
}

async function saveBotFlags(enabled, writeEnabled) {
    const res = await api('/api/settings/bot', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled, write_enabled: writeEnabled }),
    });
    if (res.success) openBotDialog();
    else toast(res.error || '更新失败');
}

async function createBotKey() {
    const name = ($('#bot-name')?.value || '').trim();
    const allowed_task_ids = ($('#bot-tasks')?.value || '*').trim();
    const allow_write = !!$('#bot-write')?.checked;
    const res = await api('/api/settings/bot/principals', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name, allowed_task_ids, allow_write }),
    });
    if (!res.success) { toast(res.error || '创建失败'); return; }
    openBotDialog(res.token);
}

async function botAct(id, act) {
    const res = await api('/api/settings/bot/principals/' + encodeURIComponent(id) + '/' + act, { method: 'POST' });
    if (!res.success) { toast(res.error || '操作失败'); return; }
    openBotDialog(act === 'rotate' ? res.token : null);
}

async function botDel(id) {
    const res = await api('/api/settings/bot/principals/' + encodeURIComponent(id), { method: 'DELETE' });
    if (res.success) openBotDialog();
    else toast(res.error || '删除失败');
}

async function openBotAudit() {
    const res = await api('/api/settings/bot/audit?limit=100');
    const items = res.items || [];
    const body = items.length
        ? items
              .map(
                  (a) =>
                      '<div class="toolRow"><div><h3>' +
                      esc(a.action) +
                      ' · ' +
                      esc(a.result_code || a.status_code) +
                      '</h3><small>' +
                      fmtTime(a.created_at) +
                      ' · ' +
                      esc(a.principal_name || a.principal_id || '-') +
                      (a.detail ? ' · ' + esc(a.detail) : '') +
                      '</small></div><span class="pill-tag">' +
                      esc(a.status_code) +
                      '</span></div>'
              )
              .join('')
        : '<div class="empty-note">暂无审计记录</div>';
    showPanel('Bot 审计日志', body + '<div class="foot"><button onclick="panel.close()">关闭</button></div>');
}

// ==================== 页面 3：运行日志与运行记录 ====================
async function renderLogsPage() {
    clearInterval(logPageTimer);
    logPageTimer = null;

    const logOptions = [
        '<option value="general" ' + (logTaskFilter === 'general' ? 'selected' : '') + '>全局日志</option>',
        ...allTasks.map((t) => '<option value="' + esc(t.id) + '" ' + (logTaskFilter === t.id ? 'selected' : '') + '>' + esc(t.name) + '</option>'),
    ].join('');
    const taskFilterOptions = [
        '<option value="">全部任务</option>',
        ...allTasks.map((t) => '<option value="' + esc(t.id) + '" ' + ((logSubTab === 'runs' ? logRunTaskFilter : logHistTaskFilter) === t.id ? 'selected' : '') + '>' + esc(t.name) + '</option>'),
    ].join('');

    let toolbar = '';
    if (logSubTab === 'runs') {
        toolbar =
            '<div class="flex" style="gap:8px;flex-wrap:wrap;margin-bottom:12px;">' +
                '<div class="tools" style="flex-wrap:wrap;">' +
                    '<div class="select" style="width:160px;"><select onchange="logRunTaskFilter=this.value; renderLogBody()" style="margin:0;padding:8px 28px 8px 10px;">' + taskFilterOptions + '</select>' + ic('down', 15) + '</div>' +
                    '<div class="select" style="width:155px;"><select onchange="logRunStateFilter=this.value; renderLogBody()" style="margin:0;padding:8px 28px 8px 10px;">' +
                        '<option value="" ' + (!logRunStateFilter ? 'selected' : '') + '>全部状态</option>' +
                        '<option value="ISSUE" ' + (logRunStateFilter === 'ISSUE' ? 'selected' : '') + '>异常与待核对</option>' +
                        '<option value="SUCCEEDED" ' + (logRunStateFilter === 'SUCCEEDED' ? 'selected' : '') + '>已完成</option>' +
                        '<option value="ACTIVE" ' + (logRunStateFilter === 'ACTIVE' ? 'selected' : '') + '>运行/排队中</option>' +
                    '</select>' + ic('down', 15) + '</div>' +
                    '<button type="button" class="pill-toggle ' + (logHideEmptyRuns ? 'on' : '') + '" onclick="logHideEmptyRuns=!logHideEmptyRuns; renderLogsPage()">' + (logHideEmptyRuns ? '已隐藏空跑' : '显示全部空跑') + '</button>' +
                '</div>' +
                '<div class="tools">' +
                    '<input id="find" placeholder="搜索任务或错误..." value="' + esc(logSearch) + '" style="margin:0;width:190px;padding:7px 10px;" oninput="logSearch=this.value; renderLogBody()">' +
                    '<button type="button" onclick="loadLogsContent()">刷新</button>' +
                '</div>' +
            '</div>';
    } else if (logSubTab === 'logs') {
        toolbar =
            '<div class="flex" style="gap:8px;flex-wrap:wrap;margin-bottom:12px;">' +
                '<div class="tools" style="flex-wrap:wrap;">' +
                    '<div class="select" style="width:185px;"><select onchange="logTaskFilter=this.value; loadLogsContent()" style="margin:0;padding:8px 28px 8px 10px;">' + logOptions + '</select>' + ic('down', 15) + '</div>' +
                    '<input placeholder="过滤关键字..." value="' + esc(logTextSearch) + '" style="margin:0;width:170px;padding:7px 10px;" oninput="logTextSearch=this.value; renderLogBody()">' +
                    '<button type="button" class="pill-toggle ' + (logAutoRefresh ? 'on' : '') + '" onclick="toggleLogAutoRefresh()">' + (logAutoRefresh ? '自动刷新：开' : '自动刷新：关') + '</button>' +
                '</div>' +
                '<div class="tools"><button type="button" onclick="loadLogsContent()">刷新</button><button type="button" onclick="clearTaskLogs()">清空</button></div>' +
            '</div>';
    } else {
        toolbar =
            '<div class="flex" style="gap:8px;flex-wrap:wrap;margin-bottom:12px;">' +
                '<div class="select" style="width:180px;"><select onchange="logHistTaskFilter=this.value; loadLogsContent()" style="margin:0;padding:8px 28px 8px 10px;">' + taskFilterOptions + '</select>' + ic('down', 15) + '</div>' +
                '<div class="tools"><input id="find" placeholder="搜索路径或状态..." value="' + esc(logSearch) + '" style="margin:0;width:210px;padding:7px 10px;" oninput="logSearch=this.value; renderLogBody()"><button type="button" onclick="loadLogsContent()">刷新</button></div>' +
            '</div>';
    }

    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head"><h1>运行日志</h1>' +
                '<div class="sub-tabs" style="margin:0;">' +
                    '<button class="' + (logSubTab === 'runs' ? 'on' : '') + '" onclick="logSubTab=\'runs\'; renderLogsPage()">运行记录</button>' +
                    '<button class="' + (logSubTab === 'logs' ? 'on' : '') + '" onclick="logSubTab=\'logs\'; renderLogsPage()">实时日志</button>' +
                    '<button class="' + (logSubTab === 'history' ? 'on' : '') + '" onclick="logSubTab=\'history\'; renderLogsPage()">文件明细</button>' +
                '</div>' +
            '</div>' +
            toolbar +
            '<div id="log-page-body"></div>' +
        '</section>';

    await loadLogsContent();
    if (logSubTab === 'logs' && logAutoRefresh && page === 3) {
        logPageTimer = setInterval(() => {
            if (page !== 3 || logSubTab !== 'logs') { clearInterval(logPageTimer); logPageTimer = null; return; }
            loadLogsContent(true);
        }, 2500);
    }
}

function toggleLogAutoRefresh() {
    logAutoRefresh = !logAutoRefresh;
    renderLogsPage();
}

async function loadLogsContent(keepScroll = false) {
    if (logSubTab === 'runs') {
        const res = await api('/api/runs?limit=200');
        runsCache = res.runs || [];
    } else if (logSubTab === 'logs') {
        const res = await api('/api/logs?task_id=' + encodeURIComponent(logTaskFilter));
        fileLogsCache = res.logs || [];
    } else {
        const q = '/api/history?limit=120' + (logHistTaskFilter ? '&task_id=' + encodeURIComponent(logHistTaskFilter) : '');
        const res = await api(q);
        fileHistoryCache = res.history || [];
    }
    renderLogBody(keepScroll);
}

function openRunDetail(runId) {
    const r = runsCache.find((x) => x.run_id === runId);
    if (!r) return;
    const st = r.stats || {};
    const sk = calcSkipped(st);
    const stCls = (r.state === 'SUCCEEDED' || r.state === 'SUCCESS') ? 'ok'
        : ['RUNNING', 'QUEUED', 'CHECKING'].includes(r.state) ? 'run'
        : ['PARTIAL_FAILED', 'NEEDS_RECONCILE'].includes(r.state) ? 'warn'
        : (r.error_code || r.state === 'FAILED') ? 'err' : '';
    const errBox = (r.error_code || r.error_message)
        ? '<div class="' + (stCls === 'warn' ? 'banner-warn' : 'banner-err') + '">' + ic('alert', 18) + '<div><b>' + esc(r.error_code || 'ERROR') + '</b>' + (r.error_message ? '<br>' + esc(r.error_message) : '') + '</div></div>'
        : '';
    dialog(
        '运行详情',
        '<div class="flex" style="margin-top:12px;"><div><h3>' + esc(r.task_name || r.task_id) + '</h3><small class="mono">' + esc(r.run_id) + '</small></div><span class="pill-tag ' + stCls + '">' + esc(runStateLabel(r.state)) + '</span></div>' +
        errBox +
        '<div class="kv-grid">' +
            '<div class="kv-item"><small>成功</small><strong>' + (st.success || 0) + '</strong></div>' +
            '<div class="kv-item"><small>跳过</small><strong>' + sk + '</strong></div>' +
            '<div class="kv-item"><small>失败</small><strong>' + (st.failed || 0) + '</strong></div>' +
            '<div class="kv-item"><small>待核对</small><strong>' + (st.uncertain || 0) + '</strong></div>' +
        '</div>' +
        '<div class="history">' +
            '<div><small>触发方式</small><span>' + esc(triggerLabel(r.trigger_source)) + '</span></div>' +
            '<div><small>开始时间</small><span>' + fmtTime(r.started_at || r.created_at) + '</span></div>' +
            '<div><small>结束时间</small><span>' + fmtTime(r.finished_at) + '</span></div>' +
            '<div><small>总耗时</small><span>' + fmtDuration(r.started_at, r.finished_at) + '</span></div>' +
        '</div>' +
        '<div class="foot"><button type="button" onclick="modal.close();logSubTab=\'logs\';logTaskFilter=\'' + escJs(r.task_id) + '\';renderLogsPage()">查看任务日志</button><button type="button" class="primary" onclick="modal.close()">关闭</button></div>'
    );
}

function renderLogBody(keepScroll = false) {
    const box = $('#log-page-body');
    if (!box) return;
    const kw = (logSearch || '').trim().toLowerCase();

    if (logSubTab === 'runs') {
        let base = runsCache.filter((r) => {
            if (logRunTaskFilter && r.task_id !== logRunTaskFilter) return false;
            if (logRunStateFilter === 'ISSUE' && !['FAILED', 'PARTIAL_FAILED', 'NEEDS_RECONCILE'].includes(r.state)) return false;
            if (logRunStateFilter === 'SUCCEEDED' && !['SUCCEEDED', 'SUCCESS'].includes(r.state)) return false;
            if (logRunStateFilter === 'ACTIVE' && !['RUNNING', 'QUEUED', 'CHECKING', 'WAITING_RECOVERY'].includes(r.state)) return false;
            if (kw && !(String(r.task_name || '') + ' ' + r.state + ' ' + (r.error_code || '') + ' ' + (r.error_message || '')).toLowerCase().includes(kw)) return false;
            return true;
        });
        let hiddenEmpty = 0;
        if (logHideEmptyRuns) {
            base = base.filter((r) => {
                const isSucc = r.state === 'SUCCEEDED' || r.state === 'SUCCESS';
                const total = Number((r.stats || {}).total || 0);
                if (isSucc && total === 0 && !r.error_code) {
                    hiddenEmpty++;
                    return false;
                }
                return true;
            });
        }
        const emptyHint = hiddenEmpty > 0
            ? '<div class="muted" style="font-size:12.5px;margin-bottom:8px;">已折叠 ' + hiddenEmpty + ' 条无变更空跑记录（0 文件），<button type="button" class="stat-btn" style="color:var(--blue);" onclick="logHideEmptyRuns=false;renderLogsPage()">展开全部</button></div>'
            : '';
        if (!base.length) { box.innerHTML = emptyHint + '<div class="empty">暂无匹配的运行记录</div>'; return; }
        box.innerHTML =
            emptyHint +
            '<div class="table-wrap"><table class="data-table"><thead><tr><th>时间</th><th>任务</th><th>触发</th><th>状态</th><th>耗时</th><th>统计</th><th></th></tr></thead><tbody>' +
            base
                .map((r) => {
                    const st = r.stats || {};
                    const sk = calcSkipped(st);
                    const canCancel = r.state === 'QUEUED' || r.state === 'WAITING_RECOVERY';
                    const stCls = (r.state === 'SUCCEEDED' || r.state === 'SUCCESS') ? 'ok'
                        : ['RUNNING', 'QUEUED', 'CHECKING'].includes(r.state) ? 'run'
                        : ['PARTIAL_FAILED', 'NEEDS_RECONCILE'].includes(r.state) ? 'warn'
                        : (r.error_code || r.state === 'FAILED') ? 'err' : '';
                    return (
                        '<tr class="tr-click" onclick="openRunDetail(\'' + escJs(r.run_id) + '\')"><td><small>' + fmtTime(r.created_at) + '</small></td><td><b>' + esc(r.task_name || r.task_id) + '</b></td><td><small>' + esc(triggerLabel(r.trigger_source)) + '</small></td><td><span class="pill-tag ' + stCls + '">' + esc(runStateLabel(r.state)) + '</span>' + (r.error_code ? '<br><small class="danger">' + esc(r.error_code) + '</small>' : '') + '</td><td><small>' + fmtDuration(r.started_at, r.finished_at) + '</small></td><td><small>成功 ' + (st.success || 0) + ' · 跳过 ' + sk + ' · 失败 ' + (st.failed || 0) + '</small></td><td onclick="event.stopPropagation()">' + (canCancel ? '<button onclick="cancelRunById(\'' + escJs(r.run_id) + '\')">取消</button>' : '') + '</td></tr>'
                    );
                })
                .join('') +
            '</tbody></table></div>';
        return;
    }

    if (logSubTab === 'logs') {
        const lkw = (logTextSearch || '').trim().toLowerCase();
        const lines = lkw ? fileLogsCache.filter((l) => String(l).toLowerCase().includes(lkw)) : fileLogsCache;
        const oldBox = box.querySelector('.log-box');
        const prevTop = oldBox ? oldBox.scrollTop : 0;
        const atBottom = oldBox ? (oldBox.scrollHeight - oldBox.scrollTop - oldBox.clientHeight < 40) : true;
        box.innerHTML = '<div class="log-box">' + formatLogLines(lines) + '</div>';
        const lb = box.querySelector('.log-box');
        if (lb) lb.scrollTop = (!keepScroll || atBottom) ? lb.scrollHeight : prevTop;
        return;
    }

    const hist = fileHistoryCache.filter((h) => !kw || ((h.path || '') + ' ' + (h.status || '')).toLowerCase().includes(kw));
    if (!hist.length) { box.innerHTML = '<div class="empty">暂无文件记录</div>'; return; }
    const statusMap = {
        SUCCESS: ['ok', '成功'],
        SYNCED: ['ok', '成功'],
        SKIPPED: ['', '跳过'],
        FAILED: ['err', '失败'],
        DELETED: ['', '已清理'],
    };
    box.innerHTML = hist
        .map((h) => {
            const [cls, label] = statusMap[h.status] || ['', h.status || '-'];
            return '<div class="log flex"><small>' + fmtTime(h.timestamp) + '</small><span>' + esc(h.path) + '</span><span class="pill-tag ' + cls + '">' + esc(label) + '</span></div>';
        })
        .join('');
}

async function clearTaskLogs() {
    await api('/api/logs/clear?task_id=' + encodeURIComponent(logTaskFilter), { method: 'POST' });
    fileLogsCache = [];
    renderLogBody();
    toast('日志已清空');
}

async function cancelRunById(runId) {
    const res = await api('/api/runs/' + encodeURIComponent(runId) + '/cancel', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ reason: '用户在界面取消' }),
    });
    if (res.success) { toast('已取消运行'); loadLogsContent(); refreshAll(); }
    else toast(res.error || '取消失败');
}

// ==================== 页面 4：系统设置 ====================
async function renderSettingsPage() {
    const [sysRes, wdRes] = await Promise.all([api('/api/settings/system'), api('/api/settings/webdav')]);
    const sys = sysRes.config || {};
    const wd = wdRes.config || {};
    const schedRunning = !!statusData.running;

    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head"><h1>系统设置</h1><small>外观偏好、存储连接、引擎参数与安全策略</small></div>' +
            '<div class="settings-grid">' +
                '<div class="panel-box">' +
                    '<h3>远端网关与连接</h3><small>管理 OpenList 与 WebDAV 目标凭据</small>' +
                    '<div class="log flex">' + ic('cloud') + '<span>OpenList <small>' + (olState.connected ? '已连接 · ' + esc(olState.url) : '未连接') + '</small></span><button type="button" onclick="go(1)">管理</button></div>' +
                    '<div class="log flex">' + ic('cloud') + '<span>WebDAV 直传 <small>' + esc(wd.url || '未配置') + '</small></span><button type="button" onclick="openWebDavDialog()">配置</button></div>' +
                    '<div class="log flex"><span>STRM 额外扩展名</span><button type="button" onclick="openExtDialog()">编辑</button></div>' +
                '</div>' +
                '<div class="panel-box">' +
                    '<h3>界面外观与布局</h3><small>仅保存在当前浏览器本地</small>' +
                    '<div class="log flex"><span>主题风格</span><button type="button" onclick="theme()">' + skinNames[pref.skin] + '</button></div>' +
                    '<div class="log flex"><span>任务默认布局</span>' + viewbar() + '</div>' +
                    '<div class="log flex"><span>紧凑列表模式</span>' + switchBtnHtml('', pref.compact, 'pref.compact=!pref.compact;savePref();render()', '紧凑列表模式') + '</div>' +
                '</div>' +
                '<div class="panel-box">' +
                    '<h3>同步引擎与安全策略</h3><small>影响全部任务的执行与清源保护</small>' +
                    '<div class="log flex"><span>后台调度器</span>' + switchBtnHtml('', schedRunning, 'toggleScheduler(' + !schedRunning + ').then(()=>renderSettingsPage())', '后台调度器') + '</div>' +
                    '<div class="log flex"><span>失败重试次数 <small>0 - 10 次</small></span><input type="number" min="0" max="10" value="' + Number(sys.sync_retry_count ?? 3) + '" style="width:86px;margin:0" onchange="saveSys({sync_retry_count:Number(this.value)})"></div>' +
                    '<div class="log flex"><span>最大并发存储数 <small>1 - 4</small></span><input type="number" min="1" max="4" value="' + Number(sys.max_concurrent_storages ?? 2) + '" style="width:86px;margin:0" onchange="saveSys({max_concurrent_storages:Number(this.value)})"></div>' +
                    '<div class="log flex"><span>子进程隔离与心跳监控</span>' + switchBtnHtml('', sys.isolate_worker_process, 'saveSys({isolate_worker_process:' + !sys.isolate_worker_process + '})', '子进程隔离与心跳监控') + '</div>' +
                    '<div class="log flex"><span>可复核自动清源总开关</span>' + switchBtnHtml('', sys.enable_verified_delete, 'saveSys({enable_verified_delete:' + !sys.enable_verified_delete + '})', '可复核自动清源总开关') + '</div>' +
                '</div>' +
                '<div class="panel-box">' +
                    '<h3>关于与运行环境</h3><small>版本、部署形态与诊断入口</small>' +
                    '<div class="log flex"><span>版本</span><strong class="mono">v' + esc(statusData.version || '-') + '</strong></div>' +
                    '<div class="log flex"><span>运行环境</span><span>' + (statusData.is_docker ? 'Docker 容器' : '本地进程') + '</span></div>' +
                    '<div class="log flex" style="align-items:flex-start"><span style="flex:0 0 auto;white-space:nowrap">配置路径</span><small class="mono" style="flex:1;min-width:0;white-space:normal;overflow-wrap:anywhere;text-align:right">' + esc(statusData.config_path || '-') + '</small></div>' +
                    '<div class="log flex"><span>脱敏诊断信息</span><button type="button" onclick="exportDiagnostics()">' + ic('download', 15) + '导出 JSON</button></div>' +
                '</div>' +
            '</div>' +
        '</section>';
}

async function saveSys(patch) {
    const res = await api('/api/settings/system', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch),
    });
    if (res.success) { toast('系统设置已保存'); renderSettingsPage(); }
    else toast(res.error || '保存失败');
}

async function openWebDavDialog() {
    const res = await api('/api/settings/webdav');
    const c = res.config || {};
    dialog(
        'WebDAV 目标配置',
        '<form id="wd-form">' +
            '<label>WebDAV 地址<input name="url" value="' + esc(c.url || '') + '" placeholder="https://example.com/dav"></label>' +
            '<div class="form-row-2"><label>用户名<input name="username" value="' + esc(c.username || '') + '"></label><label>密码<input name="password" type="password" placeholder="' + (c.has_password ? '已保存，留空不变' : '输入密码') + '"></label></div>' +
            '<div class="form-row-2"><label>根路径<input name="root_path" value="' + esc(c.root_path || '/') + '"></label><label>超时 (秒)<input name="timeout" type="number" min="5" max="300" value="' + Number(c.timeout || 30) + '"></label></div>' +
            '<div class="foot"><button type="button" onclick="testWebDavForm()">测试连接</button><button class="primary">保存配置</button></div>' +
        '</form>'
    );
    $('#wd-form').onsubmit = async (e) => {
        e.preventDefault();
        const f = e.target;
        const body = {
            url: f.url.value.trim(),
            username: f.username.value.trim(),
            password: f.password.value.trim(),
            root_path: f.root_path.value.trim() || '/',
            timeout: Number(f.timeout.value || 30),
        };
        const r = await api('/api/settings/webdav', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
        if (r.success) { modal.close(); toast('WebDAV 配置已保存'); if (page === 4) renderSettingsPage(); }
        else toast(r.error || '保存失败');
    };
}

async function testWebDavForm() {
    const f = $('#wd-form');
    if (!f) return;
    const r = await api('/api/settings/webdav/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
            url: f.url.value.trim(),
            username: f.username.value.trim(),
            password: f.password.value.trim(),
            root_path: f.root_path.value.trim() || '/',
            timeout: Number(f.timeout.value || 30),
        }),
    });
    toast(r.success ? (r.message || 'WebDAV 连接成功') : (r.error || '连接失败'));
}

async function openExtDialog() {
    const res = await api('/api/settings/extensions');
    const e = res.extensions || {};
    dialog(
        'STRM 额外扩展名',
        '<form id="ext-form">' +
            '<label>字幕扩展名<input name="subtitle" value="' + esc(e.subtitle || '.srt,.ass,.ssa,.sub,.vtt') + '"></label>' +
            '<label>图片扩展名<input name="image" value="' + esc(e.image || '.jpg,.jpeg,.png,.bmp,.gif,.webp') + '"></label>' +
            '<label>NFO 扩展名<input name="nfo" value="' + esc(e.nfo || '.nfo') + '"></label>' +
            '<label>其他扩展名<input name="other" value="' + esc(e.other || '') + '"></label>' +
            '<div class="foot"><button type="button" onclick="modal.close()">取消</button><button class="primary">保存</button></div>' +
        '</form>'
    );
    $('#ext-form').onsubmit = async (ev) => {
        ev.preventDefault();
        const f = ev.target;
        const r = await api('/api/settings/extensions', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                subtitle: f.subtitle.value.trim(),
                image: f.image.value.trim(),
                nfo: f.nfo.value.trim(),
                other: f.other.value.trim(),
            }),
        });
        if (r.success) { modal.close(); toast('扩展名设置已保存'); }
        else toast(r.error || '保存失败');
    };
}
