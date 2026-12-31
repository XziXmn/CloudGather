import type { ExtensionItem, ModuleDef, PaletteId, TaskModuleType, TaskStep } from './types'

export const ACTION_NODE_TYPES: TaskModuleType[] = [
  'file_sync',
  'strm_gen',
  'metadata_scrape',
  'metadata_complete',
  'metadata_zh',
  'media_refresh',
]

export const MODIFIERS_BY_NODE: Partial<Record<TaskModuleType, TaskModuleType[]>> = {
  file_sync: ['source_cleanup', 'filename_fix', 'keyword_filter', 'rate_limit'],
  strm_gen: ['sidecar_sync', 'cover_extract', 'strm_rename', 'strm_rewrite', 'iso_compat', 'filename_fix', 'keyword_filter', 'rate_limit'],
}

export const MODULE_CATALOG: ModuleDef[] = [
  { type: 'file_sync', name: '文件同步', short: '文件同步', category: 'core', categoryLabel: '核心同步', desc: '将源文件同步到目标存储，支持复制、硬链接与软链接', defaultConfig: { writeMode: 'copy', ifMissing: true, ifSizeDiff: true, ifNewer: true, forceOverwrite: false, slowMode: false, threads: 2 } },
  { type: 'strm_gen', name: 'STRM 生成', short: 'STRM', category: 'core', categoryLabel: '核心同步', desc: '扫描视频生成 .strm 播放文件，支持目录时间检查与 BDMV 合并', defaultConfig: { format: 'fileid', structure: 'tree', updateMode: 'incremental', dirTimeCheck: true, urlEncode: true, bdmvMerge: true, overwrite: false, keepLocalAsset: true, compareContent: false, preserveMtime: false } },
  { type: 'sidecar_sync', name: '元数据下载', short: '元数据下载', category: 'media', categoryLabel: '元数据', desc: '同步同目录的字幕、海报与 NFO 文件', defaultConfig: { sub: true, img: true, nfo: true, other: false, overwrite: false } },
  { type: 'metadata_scrape', name: '自动刮削', short: '自动刮削', category: 'media', categoryLabel: '元数据', desc: '完整四层 NFO（movie/tvshow/season/episode）与高清海报、背景、ClearLogo、季海报、单集剧照刮削', defaultConfig: { source: 'tmdb', lang: 'zh-CN', imageQuality: 'original', writeNfo: true, downloadPoster: true, downloadFanart: true, downloadClearlogo: true, downloadSeasonPoster: true, downloadEpisodeThumb: true, keepExisting: true, maxActors: '15', concurrency: '4' } },
  { type: 'metadata_complete', name: '刮削补全', short: '刮削补全', category: 'media', categoryLabel: '元数据', desc: '复用已有 NFO ID 精准补缺三层 NFO、海报、Logo、剧照与占位标题/空简介', defaultConfig: { source: 'tmdb', lang: 'zh-CN', fillNfo: true, fillPoster: true, fillFanart: false, fillClearlogo: true, fillSeasonPoster: true, fillEpisodeThumb: true, fillMissingFields: true, concurrency: '4' } },
  { type: 'metadata_zh', name: '元数据汉化', short: '元数据汉化', category: 'media', categoryLabel: '元数据', desc: '多级中文补充、日文假名检测、类型词典、Bangumi 补充与可选 AI 辅助翻译', defaultConfig: { lang: 'zh-CN', translateTitle: true, translatePlot: true, translateGenre: true, translateTagline: true, onlyNonChinese: true, fallbackBangumi: true, aiFallback: false } },
  { type: 'cover_extract', name: '封面提取', short: '封面提取', category: 'media', categoryLabel: '元数据', desc: '优先获取网盘缩略图，无图时调用 ffmpeg 截帧生成', defaultConfig: { preferCloudThumb: true, ffmpegFallback: true, sec: '12', width: '640', template: '{name}.jpg' } },
  { type: 'strm_rename', name: 'STRM 重命名', short: 'STRM 重命名', category: 'rules', categoryLabel: '命名与规则', desc: '缩短冗长影视文件名并在末尾追加网盘名称（如 龙门镖局S01E01(123pan).strm）', defaultConfig: { pattern: '{short}{(,cloud,)}.strm', cloudLabel: '', maxTitleLen: '24', stripEnglishAlias: true } },
  { type: 'strm_rewrite', name: '链接替换', short: '链接替换', category: 'rules', categoryLabel: '命名与规则', desc: '签名前替换 STRM 中的域名或路径片段，支持正则', defaultConfig: { from: '', to: '', regex: false } },
  { type: 'iso_compat', name: 'ISO 兼容', short: 'ISO 兼容', category: 'rules', categoryLabel: '命名与规则', desc: '蓝光原盘输出 .iso.strm 并避开查询参数干扰 Infuse', defaultConfig: { suffix: '.iso.strm', stripSignQuery: true } },
  { type: 'filename_fix', name: '文件名修正', short: '文件名修正', category: 'rules', categoryLabel: '命名与规则', desc: '清理非法字符并支持 230 字节超长截断', defaultConfig: { replace: '_', trim: true, compatTruncate: true } },
  { type: 'keyword_filter', name: '关键词过滤', short: '关键词过滤', category: 'rules', categoryLabel: '命名与规则', desc: '按关键词或正则排除或仅保留匹配的文件和目录', defaultConfig: { mode: 'exclude', words: '预告片, 花絮, Sample, 广告', useRegex: false } },
  { type: 'rate_limit', name: '请求限速', short: '请求限速', category: 'rules', categoryLabel: '命名与规则', desc: '扫描与下载间加入随机延时，降低网盘风控', defaultConfig: { minMs: '180', maxMs: '420' } },
  { type: 'media_refresh', name: '自动刷新', short: '自动刷新', category: 'notify', categoryLabel: '后置与清理', desc: '完成后通知飞牛影视 / Emby / Jellyfin / Plex 刷新', defaultConfig: { mode: 'targeted', servers: ['飞牛影视'], onlyOnChange: true } },
  { type: 'source_cleanup', name: '延迟清理', short: '延迟清理', category: 'notify', categoryLabel: '后置与清理', desc: '同步确认后将源文件加入待清理队列，到期双重校验删除', defaultConfig: { cleanDays: 7, cleanBase: 'synced', removeEmptyParent: true, maxParentDepth: 2, forceRemoveNonEmpty: false } },
]

export const STRM_MODE_INFO: Record<'fileid' | 'path' | 'direct' | 'custom', { label: string; short: string; desc: string; example: string }> = {
  fileid: {
    label: '文件编号模式（推荐）',
    short: '文件编号',
    desc: '写入网盘内部唯一文件 ID，播放时只需 1 次请求、起播最快，且改名或移动目录不易失效。',
    example: 'http://cirro.home.lan:8086/play/id/123云盘/89421740?exp=...&sig=...',
  },
  path: {
    label: '路径兼容模式',
    short: '路径兼容',
    desc: '写入文件在网盘中的完整路径，打开文件一眼看懂片名，各类存储通用，部分网盘多一次查询。',
    example: 'http://cirro.home.lan:8086/play/path/123云盘/电影/沙丘2.mkv?exp=...&sig=...',
  },
  direct: {
    label: '原始直链模式',
    short: '原始直链',
    desc: '直接写入 OpenList / WebDAV 的原始地址，不经过本程序转发，适合地址长期固定不变的源。',
    example: 'http://openlist:5244/d/电影/沙丘2.mkv',
  },
  custom: {
    label: '自定义地址前缀',
    short: '自定义前缀',
    desc: '由你自己填写反代域名或本地挂载路径前缀，程序把相对路径直接拼在后面。',
    example: 'https://media.yourdomain.com/电影/沙丘2.mkv',
  },
}

export const TASK_STEPS: Record<TaskStep, { label: string; short: string; desc: string }> = {
  backup: { label: '文件备份同步', short: '备份', desc: '将源文件同步到目标存储' },
  strm: { label: 'STRM 生成', short: 'STRM', desc: '生成免下载直链播放文件' },
  metadata: { label: '影视识别与刮削', short: '刮削', desc: '识别影片并写入 NFO 与封面' },
  refresh: { label: '媒体服务器刷新', short: '刷新', desc: '通知媒体服务器增量扫描' },
}

export const STORAGE_DRIVERS = [
  { id: 'local', name: '本地存储', sub: '支持实时监听与防掉盘保护', auth: 'form' as const },
  { id: 'openlist', name: 'OpenList', sub: '账密自动登录与令牌，转接各类网盘', auth: 'form' as const },
  { id: 'webdav', name: 'WebDAV', sub: '支持代理解析 / 直链模式', auth: 'form' as const },
  { id: 'pan123', name: '123 云盘', sub: '账号密码 / 扫码登录，支持离线与秒传', auth: 'oauth' as const },
  { id: 'guangya', name: '光鸭云盘', sub: '扫码 / 验证码登录，支持分享、离线与秒传', auth: 'oauth' as const },
]

export const PALETTES: Array<{ id: PaletteId; label: string; desc: string; swatch: string }> = [
  { id: 'sky', label: '晴空', desc: '清澈浅蓝', swatch: '#55B7F5' },
  { id: 'morandi', label: '莫兰迪', desc: '雾杉暖灰', swatch: '#5D7E92' },
  { id: 'chinese', label: '天青', desc: '中式月白', swatch: '#408095' },
  { id: 'dark', label: '墨砚', desc: '深空暗色', swatch: 'linear-gradient(135deg, #334155 0%, #0F172A 100%)' },
]

export const DEFAULT_GLOBAL_PROXY_URL = 'http://192.168.31.233:7890'

export const initialExtensions: ExtensionItem[] = [
  { id: 'ext_audit', name: '媒体库检查', desc: '一键排查本地媒体库缺集、1080p/4K 重片、失效 STRM 链接与未识别文件', enabled: true, fields: [{ k: 'auditDir', label: '默认检查子目录（留空扫根目录）', val: '' }] },
  { id: 'ext_scrape', name: '元数据管理', desc: '统一管理影视刮削、剧集补全、演职人员整理、备选语言自动补充、繁转简与剧集组规则', enabled: true, fields: [{ k: 'source', label: '默认识别源', val: 'tmdb' }, { k: 'lang', label: '默认匹配语言', val: 'zh-CN' }, { k: 'fallbackLanguages', label: '备选语言链', val: 'zh-CN,zh-SG,zh-HK,zh-TW,ja-JP' }, { k: 'writeNfo', label: '默认写入标准 NFO 文件', type: 'bool', val: true }, { k: 'downloadPoster', label: '默认下载海报封面', type: 'bool', val: true }, { k: 'keepExisting', label: '保留已有刮削不覆盖', type: 'bool', val: true }] },
  { id: 'ext_complete', name: '刮削补全', desc: '仅补齐缺失的 NFO、海报或背景图，绝不覆盖已有刮削文件', enabled: true, fields: [{ k: 'source', label: '默认补全源', val: 'tmdb' }, { k: 'lang', label: '默认匹配语言', val: 'zh-CN' }, { k: 'fillNfo', label: '仅补缺 NFO 文件', type: 'bool', val: true }, { k: 'fillPoster', label: '仅补缺海报（poster.jpg）', type: 'bool', val: true }, { k: 'fillFanart', label: '仅补缺背景图（fanart.jpg）', type: 'bool', val: false }] },
  { id: 'ext_zh', name: '元数据汉化', desc: '将已有英文 NFO 的标题与剧情简介替换为中文，保留原有评分与结构', enabled: true, fields: [{ k: 'lang', label: '目标中文区域', val: 'zh-CN' }, { k: 'translateTitle', label: '汉化影片标题', type: 'bool', val: true }, { k: 'translatePlot', label: '汉化剧情简介', type: 'bool', val: true }, { k: 'onlyNonChinese', label: '仅处理非中文条目', type: 'bool', val: true }] },
  { id: 'ext_meta_tmdb', name: 'TMDB', desc: '电影与剧集主元数据来源，支持自定义 API/图片镜像地址与独立代理', enabled: true, fields: [{ k: 'tmdbApiKey', label: 'TMDB API 密钥', val: '' }, { k: 'tmdbApiBaseUrl', label: '替代 TMDB API 地址', val: '' }, { k: 'tmdbImgBaseUrl', label: '替代 TMDB 图片地址', val: '' }, { k: 'useProxy', label: '复用全局网络代理', type: 'bool', val: true }, { k: 'proxyUrl', label: '独立代理地址', val: '' }] },
  { id: 'ext_meta_bangumi', name: 'Bangumi', desc: '番剧与动画元数据来源，支持分集信息与中文条目补全，免令牌即可搜索公开条目', enabled: true, fields: [{ k: 'bangumiToken', label: 'Bangumi 访问令牌（可选）', val: '' }, { k: 'useProxy', label: '复用全局网络代理', type: 'bool', val: true }, { k: 'proxyUrl', label: '独立代理地址', val: '' }] },
  { id: 'ext_meta_douban', name: '豆瓣', desc: '免密钥中文影视搜索与缺失中文标题/简介补充，适合华语与热门剧集识别', enabled: true, fields: [{ k: 'fallbackOnMissingZh', label: '缺中文时自动使用豆瓣补充', type: 'bool', val: true }, { k: 'useProxy', label: '复用全局网络代理', type: 'bool', val: false }, { k: 'proxyUrl', label: '独立代理地址', val: '' }] },
  { id: 'ext_meta_fanart', name: 'Fanart.tv', desc: '高清透明标题 Logo（ClearLogo）、横幅与艺术图补充来源，需配置个人密钥', enabled: true, fields: [{ k: 'fanartApiKey', label: 'Fanart.tv API 密钥', val: '' }, { k: 'useProxy', label: '复用全局网络代理', type: 'bool', val: true }, { k: 'proxyUrl', label: '独立代理地址', val: '' }] },
  { id: 'ext_rewrite', name: 'STRM 内容替换', desc: '生成 STRM 时在签名前替换 URL 或路径内容，支持普通/正则替换', enabled: false, fields: [{ k: 'from', label: '查找内容', val: '' }, { k: 'to', label: '替换为', val: '' }, { k: 'regex', label: '启用正则表达式', type: 'bool', val: false }] },
  { id: 'ext_clean', name: '非法文件名修正', desc: '去除非法字符，支持 230 字节超长截断并保留海报与字幕后缀', enabled: false, fields: [{ k: 'replace', label: '非法字符替换为', val: '_' }, { k: 'trim', label: '自动去除首尾空格', type: 'bool', val: true }, { k: 'compatTruncate', label: '超长文件名自动截断（230 字节内）', type: 'bool', val: true }] },
  { id: 'ext_fnos', name: '飞牛影视刷新', desc: '任务完成后通知飞牛影视增量扫描指定媒体库目录', enabled: true, fields: [{ k: 'debounce', label: '重复通知合并等待（秒）', val: '8' }, { k: 'host', label: '飞牛影视地址（可选）', val: '' }, { k: 'token', label: '访问令牌（可选）', val: '' }] },
  { id: 'ext_iso', name: 'Infuse ISO 兼容', desc: '将蓝光原盘镜像输出为 .iso.strm，避免签名参数干扰 Infuse 识别', enabled: true, fields: [{ k: 'suffix', label: 'ISO 输出后缀', val: '.iso.strm' }, { k: 'stripSignQuery', label: '避开签名参数干扰', type: 'bool', val: true }] },
  { id: 'ext_skip', name: '文件名关键词过滤', desc: '支持排除或仅保留双模式与正则匹配，作用于目录、视频和伴随文件', enabled: true, fields: [{ k: 'mode', label: '匹配模式', val: 'exclude' }, { k: 'words', label: '关键词列表', val: '预告片, 花絮, Sample, 广告, QQ群' }, { k: 'useRegex', label: '启用正则', type: 'bool', val: false }] },
  { id: 'ext_name', name: 'STRM 重命名', desc: '缩短冗长影视文件名并在末尾追加网盘名称，支持自定义模板与内置 AI 识别', enabled: false, fields: [{ k: 'pattern', label: '文件名模板', val: '{short}{(,cloud,)}.strm' }, { k: 'cloudLabel', label: '自定义网盘标签', val: '' }, { k: 'maxTitleLen', label: '片名最大字数 (0 不截断)', val: '24' }, { k: 'stripEnglishAlias', label: '缩短中文片名时去除附带英文译名', type: 'bool', val: true }, { k: 'useAi', label: '命名不规范时调用内置 AI 识别片名', type: 'bool', val: false }] },
  { id: 'ext_delay', name: '任务请求延时', desc: '在列举目录与复制文件后加入随机延时（失败同样延时），降低网盘风控', enabled: true, fields: [{ k: 'minMs', label: '最小延时（毫秒）', val: '180' }, { k: 'maxMs', label: '最大延时（毫秒）', val: '420' }] },
  { id: 'ext_scan', name: '高级扫描过滤设置', desc: '覆盖全局视频后缀、伴随文件后缀与大小上下限（.cas 秒传文件不受限制）', enabled: false, fields: [{ k: 'mediaExts', label: '视频文件后缀', val: '' }, { k: 'copyExts', label: '伴随文件后缀', val: '' }, { k: 'minSizeMB', label: '最小体积（MB）', val: '0' }, { k: 'maxSizeMB', label: '最大体积（MB）', val: '0' }, { k: 'ignoreRegex', label: '排除路径正则', val: '(^|/)@eaDir($|/)' }] },
  { id: 'ext_thumb', name: '提取视频封面', desc: '优先下载网盘缩略图，无图时调用 ffmpeg 截取视频画面作封面', enabled: false, fields: [{ k: 'preferCloudThumb', label: '优先使用网盘缩略图', type: 'bool', val: true }, { k: 'ffmpegFallback', label: '无缩略图时调用 ffmpeg 抽帧', type: 'bool', val: true }, { k: 'sec', label: '截取时间点（秒）', val: '12' }, { k: 'width', label: '输出宽度', val: '640' }, { k: 'template', label: '封面文件名模板', val: '{name}.jpg' }] },
]
