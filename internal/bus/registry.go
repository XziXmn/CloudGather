package bus

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// Permission tiers matching the 4-level MCP client credential model.
const (
	PermRead   = "read"   // 仅查询
	PermRun    = "run"    // 允许运行与重试
	PermConfig = "config" // 允许创建与修改配置
	PermClean  = "clean"  // 允许执行整理与清理
)

// Principal identifies the caller (Web UI, external MCP client, CLI, webhook).
type Principal struct {
	ID    string
	Name  string
	Kind  string // human|ai|system
	Perms []string
}

// AdminPrincipal represents the authenticated local Web UI / CLI operator.
func AdminPrincipal() Principal {
	return Principal{
		ID:    "admin",
		Name:  "我",
		Kind:  "human",
		Perms: []string{PermRead, PermRun, PermConfig, PermClean},
	}
}

// HasPerm checks whether the principal holds the requested permission tier.
// Fail-closed: empty perm is only allowed for human/system operators.
func (p Principal) HasPerm(perm string) bool {
	if p.Kind == "human" || p.Kind == "system" {
		return true
	}
	if perm == "" {
		return false
	}
	return slices.Contains(p.Perms, perm)
}

// Operation represents one single-source-of-truth capability exposed to REST, MCP & CLI.
type Operation struct {
	ID          string                                                                       `json:"id"`
	Domain      string                                                                       `json:"domain"`
	Summary     string                                                                       `json:"summary"`
	Perm        string                                                                       `json:"perm"`
	HumanOnly   bool                                                                         `json:"humanOnly,omitempty"`
	Method      string                                                                       `json:"method"`
	Path        string                                                                       `json:"path"`
	InputSchema json.RawMessage                                                              `json:"inputSchema"`
	Handler     func(ctx context.Context, p Principal, rawArgs json.RawMessage) (any, error) `json:"-"`
}

// Registry is the unified capability registry (no approval queues; direct permission checks + UndoJournal).
type Registry struct {
	mu       sync.RWMutex
	ops      map[string]Operation
	order    []string
	undoing  map[string]bool
	rollback map[string]func(ctx context.Context, p Principal, entry store.UndoEntry) error
	db       *store.DB
}

// NewRegistry creates a capability registry backed by SQLite audit & undo logs.
func NewRegistry(db *store.DB) *Registry {
	return &Registry{
		ops:      make(map[string]Operation),
		undoing:  make(map[string]bool),
		rollback: make(map[string]func(ctx context.Context, p Principal, entry store.UndoEntry) error),
		db:       db,
	}
}

// Register adds or replaces an operation in the bus.
func (r *Registry) Register(op Operation) {
	if len(op.InputSchema) == 0 {
		op.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.ops[op.ID]; !exists {
		r.order = append(r.order, op.ID)
	}
	r.ops[op.ID] = op
}

// RegisterRollback binds a reversal function for a given operation ID.
func (r *Registry) RegisterRollback(opID string, fn func(ctx context.Context, p Principal, entry store.UndoEntry) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rollback[opID] = fn
}

// List returns all registered operations in deterministic registration order.
func (r *Registry) List() []Operation {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Operation, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.ops[id])
	}
	return out
}

// Get retrieves an operation by ID.
func (r *Registry) Get(id string) (Operation, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	op, ok := r.ops[id]
	return op, ok
}

// Call executes an operation with 4-level permission enforcement and panic recovery.
func (r *Registry) Call(ctx context.Context, p Principal, id string, rawArgs json.RawMessage) (res any, err error) {
	op, ok := r.Get(id)
	if !ok {
		return nil, fmt.Errorf("未知操作：%s", id)
	}
	if !p.HasPerm(op.Perm) {
		return nil, fmt.Errorf("当前密钥权限不足，操作「%s」需要「%s」权限", id, op.Perm)
	}
	if op.HumanOnly && p.Kind != "human" && p.Kind != "system" {
		return nil, fmt.Errorf("安全保护：操作「%s」仅限人类管理员在 Web 端或 CLI 执行", id)
	}
	if len(rawArgs) == 0 || string(rawArgs) == "null" {
		rawArgs = json.RawMessage(`{}`)
	}
	defer func() {
		if pv := recover(); pv != nil {
			res = nil
			err = fmt.Errorf("操作「%s」执行异常：%v", id, pv)
		}
	}()
	return op.Handler(ctx, p, rawArgs)
}

// Undo reverses a previously recorded audit entry via its UndoJournal payload.
// Enforces the permission tier of the original operation to prevent cross-tier privilege escalation.
func (r *Registry) Undo(ctx context.Context, p Principal, auditID string) (err error) {
	r.mu.Lock()
	if r.undoing == nil {
		r.undoing = make(map[string]bool)
	}
	if r.undoing[auditID] {
		r.mu.Unlock()
		return fmt.Errorf("该操作正在撤销中，请勿重复点击")
	}
	r.undoing[auditID] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.undoing, auditID)
		r.mu.Unlock()
		if pv := recover(); pv != nil {
			err = fmt.Errorf("撤销操作执行异常：%v", pv)
		}
	}()

	entry, err := r.db.GetUndoByAuditID(auditID)
	if err != nil {
		return fmt.Errorf("未找到可撤销的记录（%s）：%w", auditID, err)
	}
	if entry.UndoneAt != "" {
		return fmt.Errorf("该操作已撤销，无需重复操作")
	}
	trimmedPayload := strings.TrimSpace(entry.PayloadJSON)
	if trimmedPayload == "" || trimmedPayload == "{}" || trimmedPayload == "null" {
		return fmt.Errorf("该撤销记录的回滚载荷已过期清理，无法撤销")
	}
	requiredPerm := PermClean
	if op, ok := r.Get(entry.OperationID); ok {
		if op.HumanOnly && p.Kind != "human" && p.Kind != "system" {
			return fmt.Errorf("安全保护：禁止 AI 客户端撤销仅限人类管理的操作「%s」", entry.OperationID)
		}
		if op.Perm != "" {
			requiredPerm = op.Perm
		}
	} else if entry.OperationID == "pipeline.delete" || entry.OperationID == "storage.delete" {
		requiredPerm = PermConfig
	}
	if !p.HasPerm(requiredPerm) {
		return fmt.Errorf("当前密钥权限不足，撤销「%s」需要「%s」权限", entry.OperationID, requiredPerm)
	}
	r.mu.RLock()
	fn, ok := r.rollback[entry.OperationID]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("该操作类型不支持自动撤销：%s", entry.OperationID)
	}
	if err := fn(ctx, p, entry); err != nil {
		return err
	}
	return r.db.MarkAuditUndoneWithActor(auditID, entry.ID, p.Name, p.Kind)
}
