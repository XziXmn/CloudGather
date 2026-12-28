package storage

import (
	"encoding/json"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func init() {
	RegisterDriverFactory("local", 10, DriverDescriptor{
		ID:     "local",
		Name:   "本地存储",
		Sub:    "支持实时监听与防掉盘保护",
		Auth:   "form",
		Schema: json.RawMessage(`[{"k":"root_path","label":"根目录路径","type":"text"},{"k":"mount_file","label":"挂载标识文件（可选）","type":"text"}]`),
	}, func(cfg DriverConfig) (Driver, error) {
		return NewLocalDriver(cfg.RootPath, cfg.MountGuard, cfg.MountFile), nil
	}, func(DriverConfig) Capabilities {
		return Capabilities{CanWrite: true, Mode: "native"}
	})

	RegisterDriverFactory("openlist", 20, DriverDescriptor{
		ID:     "openlist",
		Name:   "OpenList",
		Sub:    "支持账密自动登录与令牌，转接各类网盘",
		Auth:   "form",
		Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"username","label":"用户名（与令牌二选一）","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"token","label":"访问令牌（可选）","type":"password"},{"k":"public_url","label":"外网直链地址（可选）","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`),
	}, func(cfg DriverConfig) (Driver, error) {
		return NewOpenListDriver(store.StorageConfig{
			RootPath:   cfg.RootPath,
			Host:       cfg.Host,
			Username:   cfg.Username,
			Password:   cfg.Password,
			Token:      cfg.Token,
			MountFile:  cfg.MountFile,
			TimeoutSec: cfg.TimeoutSec,
			PublicURL:  cfg.PublicURL,
			Extra:      cfg.Extra,
		}), nil
	}, func(DriverConfig) Capabilities {
		return Capabilities{CanWrite: true, Mode: "native"}
	})

	RegisterDriverFactory("webdav", 30, DriverDescriptor{
		ID:     "webdav",
		Name:   "WebDAV",
		Sub:    "支持代理解析 / 直链模式",
		Auth:   "form",
		Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"username","label":"用户名","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"root_path","label":"根路径","type":"text"},{"k":"strm_mode","label":"STRM 模式（proxy 代理解析 / direct 直链）","type":"text"}]`),
	}, func(cfg DriverConfig) (Driver, error) {
		return NewWebDAVDriver(store.StorageConfig{
			RootPath:   cfg.RootPath,
			Host:       cfg.Host,
			Username:   cfg.Username,
			Password:   cfg.Password,
			Token:      cfg.Token,
			MountFile:  cfg.MountFile,
			TimeoutSec: cfg.TimeoutSec,
			PublicURL:  cfg.PublicURL,
			Extra:      cfg.Extra,
		}), nil
	}, func(DriverConfig) Capabilities {
		return Capabilities{CanWrite: true, Mode: "native"}
	})
}
