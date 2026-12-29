package store

import (
	"fmt"
	"net"
	"sort"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
)

// ServerProfile stores connection settings for one Factorio RCON server target.
// Follows CLI-Server paradigm: explicit persisted target, strict loopback default unless allowRemote=true,
// and NO default server when multiple servers are configured.
type ServerProfile struct {
	Host             string `json:"host"`
	RCONPort         int    `json:"rconPort"`
	RCONPassword     string `json:"rconPassword"`
	AllowRemote      bool   `json:"allowRemote,omitempty"`
	DefaultActor     string `json:"defaultActor,omitempty"`
	ScriptOutputDir  string `json:"scriptOutputDir,omitempty"`
	ConnectTimeoutMs int    `json:"connectTimeoutMs,omitempty"`
	RPCTimeoutMs     int    `json:"rpcTimeoutMs,omitempty"`
	IdleTimeoutMs    int    `json:"idleTimeoutMs,omitempty"`
}

// Validate checks ServerProfile fields for safety and completeness.
func (p ServerProfile) Validate(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("服务器配置名称不能为空")
	}
	host := strings.TrimSpace(p.Host)
	if host == "" {
		return fmt.Errorf("服务器 %q 缺少 host", name)
	}
	if !p.AllowRemote && !isLoopbackHost(host) {
		return fmt.Errorf("服务器 %q 的 host=%q 为非回环地址；若需连接远端服务器请显式开启 allowRemote", name, host)
	}
	if p.RCONPort < 1 || p.RCONPort > 65535 {
		return fmt.Errorf("服务器 %q 的 rconPort=%d 非法（有效范围 1..65535）", name, p.RCONPort)
	}
	if p.ConnectTimeoutMs < 0 || p.RPCTimeoutMs < 0 || p.IdleTimeoutMs < 0 {
		return fmt.Errorf("服务器 %q 的超时参数不能为负数", name)
	}
	return nil
}

// ResolveServer selects the active ServerProfile according to strict single/multi-server rules:
//   - explicit name given: look up directly (fail NotFound if absent)
//   - empty name + 0 servers: fail ConfigInvalid with setup hint
//   - empty name + 1 server: return the sole server
//   - empty name + >1 servers: FAIL FAST (multi-server mode forbids implicit defaults)
func (c Config) ResolveServer(explicitName string) (string, ServerProfile, error) {
	key := strings.TrimSpace(explicitName)
	if key != "" {
		srv, ok := c.Servers[key]
		if !ok {
			return "", ServerProfile{}, exitcode.NotFoundErr(
				"SERVER_NOT_FOUND",
				fmt.Sprintf("未找到服务器配置 %q（已配置: %s）", key, strings.Join(c.SortedServerNames(), ", ")),
			)
		}
		return key, srv, nil
	}
	names := c.SortedServerNames()
	switch len(names) {
	case 0:
		return "", ServerProfile{}, exitcode.ConfigErr(
			"NO_SERVER_CONFIGURED",
			"尚未配置任何 Factorio RCON 服务器；请先使用 `efactorio config server add` 添加连接目标",
			nil,
		)
	case 1:
		return names[0], c.Servers[names[0]], nil
	default:
		return "", ServerProfile{}, exitcode.InvalidArg(
			fmt.Sprintf("已配置多个服务器（%s），多目标模式下严禁隐式默认，请通过 --server 或 EFACTORIO_SERVER 显式指定目标", strings.Join(names, ", ")),
		)
	}
}

// SortedServerNames returns deterministic sorted names of configured servers.
func (c Config) SortedServerNames() []string {
	if len(c.Servers) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Servers))
	for k := range c.Servers {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// UpsertServer persists or updates a named ServerProfile under optimistic lock.
func (s *Store) UpsertServer(name string, profile ServerProfile, expectedVersion *int, dryRun bool) (Config, error) {
	cleanName := strings.TrimSpace(name)
	if err := profile.Validate(cleanName); err != nil {
		return Config{}, exitcode.InvalidArg(err.Error())
	}
	mutate := func(cur Config) (Config, error) {
		if expectedVersion != nil && *expectedVersion != cur.Version {
			return Config{}, exitcode.ConflictErr(
				"VERSION_CONFLICT",
				fmt.Sprintf("配置版本冲突：期望版本 %d，当前实际版本 %d", *expectedVersion, cur.Version),
			).WithDetail("expectedVersion", *expectedVersion).WithDetail("actualVersion", cur.Version)
		}
		next := cur
		next.Servers = make(map[string]ServerProfile, len(cur.Servers)+1)
		for k, v := range cur.Servers {
			next.Servers[k] = v
		}
		next.Servers[cleanName] = profile
		next.Version = cur.Version + 1
		return next, nil
	}
	if dryRun {
		cur, err := s.Load()
		if err != nil {
			return Config{}, err
		}
		return mutate(cur)
	}
	var saved Config
	err := s.dir.WithWriteLock(func() error {
		cur, err := s.Load()
		if err != nil {
			return err
		}
		next, err := mutate(cur)
		if err != nil {
			return err
		}
		if err := s.saveLocked(next); err != nil {
			return err
		}
		saved = next
		return nil
	})
	return saved, err
}

// RemoveServer deletes a named ServerProfile under optimistic lock.
func (s *Store) RemoveServer(name string, expectedVersion *int, dryRun bool) (Config, error) {
	cleanName := strings.TrimSpace(name)
	mutate := func(cur Config) (Config, error) {
		if expectedVersion != nil && *expectedVersion != cur.Version {
			return Config{}, exitcode.ConflictErr(
				"VERSION_CONFLICT",
				fmt.Sprintf("配置版本冲突：期望版本 %d，当前实际版本 %d", *expectedVersion, cur.Version),
			)
		}
		if _, exists := cur.Servers[cleanName]; !exists {
			return Config{}, exitcode.NotFoundErr("SERVER_NOT_FOUND", fmt.Sprintf("服务器配置 %q 不存在", cleanName))
		}
		next := cur
		next.Servers = make(map[string]ServerProfile, len(cur.Servers)-1)
		for k, v := range cur.Servers {
			if k != cleanName {
				next.Servers[k] = v
			}
		}
		next.Version = cur.Version + 1
		return next, nil
	}
	if dryRun {
		cur, err := s.Load()
		if err != nil {
			return Config{}, err
		}
		return mutate(cur)
	}
	var saved Config
	err := s.dir.WithWriteLock(func() error {
		cur, err := s.Load()
		if err != nil {
			return err
		}
		next, err := mutate(cur)
		if err != nil {
			return err
		}
		if err := s.saveLocked(next); err != nil {
			return err
		}
		saved = next
		return nil
	})
	return saved, err
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}
