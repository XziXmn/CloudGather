package storage

import (
	"fmt"
	"sort"
	"sync"
)

// DriverFactory creates a Driver instance from a store-agnostic DriverConfig.
type DriverFactory func(cfg DriverConfig) (Driver, error)

// CapabilitiesFunc computes live Capabilities from a DriverConfig.
type CapabilitiesFunc func(cfg DriverConfig) Capabilities

type registeredDriver struct {
	order   int
	desc    DriverDescriptor
	factory DriverFactory
	capsFn  CapabilitiesFunc
}

var (
	regMu         sync.RWMutex
	regByID       = make(map[string]registeredDriver)
	driverAliases = make(map[string]string)
	authByType    = make(map[string]CloudAuthProvider)
)

// RegisterDriverAlias registers a hidden compatibility alias pointing to an existing driver ID.
// Aliases work in HasDriver / OpenDriverWithConfig / CapabilitiesForConfig,
// but are omitted from RegisteredDescriptors / ListDrivers.
func RegisterDriverAlias(alias, target string) {
	if alias == "" || target == "" || alias == target {
		return
	}
	regMu.Lock()
	driverAliases[alias] = target
	regMu.Unlock()
}

func resolveDriverIDLocked(id string) string {
	if target, ok := driverAliases[id]; ok {
		return target
	}
	return id
}

// RegisterAuthProvider registers an interactive cloud auth provider for a driver type.
func RegisterAuthProvider(driverType string, p CloudAuthProvider) {
	if driverType == "" || p == nil {
		return
	}
	regMu.Lock()
	authByType[driverType] = p
	regMu.Unlock()
}

// GetAuthProvider retrieves a registered interactive cloud auth provider.
func GetAuthProvider(driverType string) (CloudAuthProvider, bool) {
	regMu.RLock()
	p, ok := authByType[driverType]
	regMu.RUnlock()
	return p, ok
}

// RegisterDriverFactory registers a pluggable storage driver backend.
// Decoupled provider packages call this from init() so they can be detached via Go build tags.
func RegisterDriverFactory(id string, order int, desc DriverDescriptor, factory DriverFactory, capsFn CapabilitiesFunc) {
	if id == "" || factory == nil {
		return
	}
	if desc.ID == "" {
		desc.ID = id
	}
	regMu.Lock()
	regByID[id] = registeredDriver{
		order:   order,
		desc:    desc,
		factory: factory,
		capsFn:  capsFn,
	}
	regMu.Unlock()
}

// HasDriver reports whether a driver factory is registered in the current binary.
func HasDriver(id string) bool {
	regMu.RLock()
	_, ok := regByID[resolveDriverIDLocked(id)]
	regMu.RUnlock()
	return ok
}

// RegisteredDescriptors returns all registered driver descriptors ordered deterministically.
func RegisteredDescriptors() []DriverDescriptor {
	regMu.RLock()
	items := make([]registeredDriver, 0, len(regByID))
	for _, r := range regByID {
		items = append(items, r)
	}
	regMu.RUnlock()
	sort.Slice(items, func(i, j int) bool {
		if items[i].order != items[j].order {
			return items[i].order < items[j].order
		}
		return items[i].desc.ID < items[j].desc.ID
	})
	out := make([]DriverDescriptor, 0, len(items))
	for _, it := range items {
		out = append(out, it.desc)
	}
	return out
}

// OpenDriverWithConfig instantiates a registered driver using a narrow DriverConfig.
func OpenDriverWithConfig(cfg DriverConfig) (Driver, error) {
	regMu.RLock()
	entry, ok := regByID[resolveDriverIDLocked(cfg.DriverType)]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("当前构建未启用或不支持该存储驱动：%s", cfg.DriverType)
	}
	return entry.factory(cfg)
}

// CapabilitiesForConfig computes the live capability matrix for a DriverConfig.
func CapabilitiesForConfig(cfg DriverConfig) Capabilities {
	regMu.RLock()
	entry, ok := regByID[resolveDriverIDLocked(cfg.DriverType)]
	regMu.RUnlock()
	if !ok {
		return Capabilities{Mode: "unavailable"}
	}
	if entry.capsFn != nil {
		return entry.capsFn(cfg)
	}
	return Capabilities{CanWrite: !entry.desc.ReadOnly, Mode: "default"}
}
