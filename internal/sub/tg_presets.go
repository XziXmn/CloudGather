package sub

// PresetTGChannel describes a curated public Telegram channel aggregated from open-source references
// (PanSou, TGAutoSaveDrive, TgtoDrive, CloudSaver), focused on Guangya, 123pan, and magnet sources.
type PresetTGChannel struct {
	ChatRef   string   `json:"chatRef"`
	Title     string   `json:"title"`
	DriveTags []string `json:"driveTags"`
	Priority  int      `json:"priority"`
	Source    string   `json:"source"`
	Added     bool     `json:"added,omitempty"`
}

// DefaultPresetTGChannels returns the curated list of 13 public TG channels.
func DefaultPresetTGChannels() []PresetTGChannel {
	return []PresetTGChannel{
		{ChatRef: "@duck_pan", Title: "光鸭资源频道", DriveTags: []string{"guangya"}, Priority: 10, Source: "内置"},
		{ChatRef: "@seedhub_pro", Title: "SeedHub 影视动漫", DriveTags: []string{"123", "guangya", "magnet"}, Priority: 12, Source: "PanSou"},
		{ChatRef: "@regeng123", Title: "123 盘热更剧集", DriveTags: []string{"123"}, Priority: 15, Source: "TGAutoSaveDrive"},
		{ChatRef: "@yp123pan", Title: "123 云盘影视资源", DriveTags: []string{"123"}, Priority: 20, Source: "PanSou"},
		{ChatRef: "@xx123pan", Title: "小小 123 云盘分享", DriveTags: []string{"123"}, Priority: 25, Source: "PanSou"},
		{ChatRef: "@yingshifenxiang123", Title: "123 影视分享", DriveTags: []string{"123"}, Priority: 30, Source: "PanSou"},
		{ChatRef: "@zyfb123", Title: "123 资源发布", DriveTags: []string{"123"}, Priority: 35, Source: "PanSou"},
		{ChatRef: "@wp123zy", Title: "123 网盘资源", DriveTags: []string{"123"}, Priority: 40, Source: "PanSou"},
		{ChatRef: "@tgsearchers7", Title: "TG 综合搜盘频道", DriveTags: []string{"123", "guangya", "magnet"}, Priority: 45, Source: "PanSou"},
		{ChatRef: "@Oscar_4Kmovies", Title: "4K 影视综合频道", DriveTags: []string{"123", "magnet"}, Priority: 50, Source: "PanSou"},
		{ChatRef: "@dianyingshare", Title: "电影资源分享", DriveTags: []string{"123", "magnet"}, Priority: 55, Source: "PanSou"},
		{ChatRef: "@Q_dongman", Title: "番剧动漫分享", DriveTags: []string{"123", "magnet"}, Priority: 60, Source: "PanSou"},
		{ChatRef: "@leoziyuan", Title: "综合网盘资源", DriveTags: []string{"123", "guangya"}, Priority: 65, Source: "PanSou"},
	}
}
