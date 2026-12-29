package cli

import (
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/store"
)

func (a *appContext) cmdConfigServer(args []string) error {
	sub := "list"
	rest := args
	if len(args) > 0 {
		first := args[0]
		if first == "-h" || first == "--help" {
			return printSubcommandHelp(a.stdout, "config")
		}
		if !strings.HasPrefix(first, "-") {
			sub = strings.ToLower(first)
			rest = args[1:]
		}
	}
	switch sub {
	case "list":
		return a.cmdConfigServerList(rest)
	case "add":
		return a.cmdConfigServerAdd(rest)
	case "remove":
		return a.cmdConfigServerRemove(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("config server 未知子命令 %q（支持 list / add / remove）", sub))
	}
}

func (a *appContext) cmdConfigServerList(rest []string) error {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "config")
			}
			if handled {
				continue
			}
		}
		return exitcode.InvalidArg(fmt.Sprintf("config server list 不支持参数 %q", arg))
	}

	st, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	safeCfg := redactConfig(cfg)
	names := safeCfg.SortedServerNames()
	if a.jsonMode {
		servers := safeCfg.Servers
		if servers == nil {
			servers = map[string]store.ServerProfile{}
		}
		if names == nil {
			names = []string{}
		}
		return a.writeJSON(map[string]any{
			"dataDir": resolved,
			"version": safeCfg.Version,
			"count":   len(names),
			"names":   names,
			"servers": servers,
		})
	}
	if len(names) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "尚未配置任何 Factorio RCON 服务器（可使用 `efactorio config server add` 添加）")
		return nil
	}
	for _, name := range names {
		srv := safeCfg.Servers[name]
		pw := srv.RCONPassword
		if pw == "" {
			pw = "(未设置)"
		}
		_, _ = fmt.Fprintf(a.stdout, "%-14s %s:%d password=%s allowRemote=%v defaultActor=%q\n",
			name, srv.Host, srv.RCONPort, pw, srv.AllowRemote, srv.DefaultActor)
	}
	return nil
}

type serverAddState struct {
	name        string
	profile     store.ServerProfile
	hostSet     bool
	portSet     bool
	pwDirectSet bool
	pwDirectVal string
	pwFileSet   bool
	pwFilePath  string
	expectedVer *int
	dryRun      bool
}

func (a *appContext) cmdConfigServerAdd(rest []string) error {
	var st serverAddState
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applyServerAddFlag(rest, &i, arg, &st)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "config")
			}
			continue
		}
		if st.name != "" {
			return exitcode.InvalidArg(fmt.Sprintf("config server add 收到多余位置参数 %q", arg))
		}
		st.name = strings.TrimSpace(arg)
	}

	if st.name == "" {
		return exitcode.InvalidArg("config server add 缺少服务器名称 <name>")
	}
	if !st.hostSet {
		return exitcode.InvalidArg("config server add 缺少必填参数 --host")
	}
	if !st.portSet {
		return exitcode.InvalidArg("config server add 缺少必填参数 --port")
	}

	sess := ioinput.NewSession(a.stdin)
	pw, pwProvided, err := sess.ReadTextOption(st.pwDirectSet, st.pwDirectVal, st.pwFileSet, st.pwFilePath, "password")
	if err != nil {
		return err
	}
	if !pwProvided {
		return exitcode.InvalidArg("config server add 必须通过 --password 或 --password-file 提供 RCON 密码")
	}
	if st.pwFileSet {
		pw = strings.TrimRight(pw, "\r\n")
	}
	st.profile.RCONPassword = pw

	cfgStore, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := cfgStore.UpsertServer(st.name, st.profile, st.expectedVer, st.dryRun)
	if err != nil {
		return err
	}
	safeSaved := redactConfig(saved)
	safeSrv := redactServer(st.profile)
	if a.jsonMode {
		return a.writeJSON(map[string]any{
			"dryRun":  st.dryRun,
			"name":    st.name,
			"dataDir": resolved,
			"server":  safeSrv,
			"config":  safeSaved,
		})
	}
	if st.dryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 服务器配置 %q 校验通过（%s:%d，目标版本=%d，未写入磁盘）\n",
			st.name, safeSrv.Host, safeSrv.RCONPort, safeSaved.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已保存服务器配置 %q（%s:%d，版本=%d，目录=%s）\n",
		st.name, safeSrv.Host, safeSrv.RCONPort, safeSaved.Version, resolved.Path)
	return nil
}

func (a *appContext) applyServerAddFlag(rest []string, idx *int, arg string, st *serverAddState) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--host":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.profile.Host = strings.TrimSpace(raw)
		st.hostSet = true
		return false, nil
	case "--port":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parsePosInt(raw, name)
		if err != nil {
			return false, err
		}
		st.profile.RCONPort = v
		st.portSet = true
		return false, nil
	case "--password":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.pwDirectSet = true
		st.pwDirectVal = raw
		return false, nil
	case "--password-file":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.pwFileSet = true
		st.pwFilePath = raw
		return false, nil
	case "--allow-remote":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.profile.AllowRemote = val
		return false, nil
	case "--default-actor":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.profile.DefaultActor = strings.TrimSpace(raw)
		return false, nil
	case "--script-output-dir":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.profile.ScriptOutputDir = strings.TrimSpace(raw)
		return false, nil
	case "--connect-timeout-ms":
		return applyTimeoutField(rest, idx, name, inline, hasInline, &st.profile.ConnectTimeoutMs)
	case "--rpc-timeout-ms":
		return applyTimeoutField(rest, idx, name, inline, hasInline, &st.profile.RPCTimeoutMs)
	case "--idle-timeout-ms":
		return applyTimeoutField(rest, idx, name, inline, hasInline, &st.profile.IdleTimeoutMs)
	case "--expected-version":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, err
		}
		st.expectedVer = &v
		return false, nil
	case "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.dryRun = val
		return false, nil
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("config server add 不支持参数 %q", arg))
		}
		return false, nil
	}
}

func applyTimeoutField(rest []string, idx *int, name, inline string, hasInline bool, dst *int) (bool, error) {
	raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
	if err != nil {
		return false, err
	}
	v, err := parseNonNegInt(raw, name)
	if err != nil {
		return false, err
	}
	*dst = v
	return false, nil
}

type serverRemoveState struct {
	targetName  string
	expectedVer *int
	dryRun      bool
}

func (a *appContext) applyServerRemoveFlag(rest []string, idx *int, arg string, st *serverRemoveState) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.dryRun = val
		return false, nil
	case "--expected-version":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, err
		}
		st.expectedVer = &v
		return false, nil
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("config server remove 不支持参数 %q", arg))
		}
		return false, nil
	}
}

func (a *appContext) cmdConfigServerRemove(rest []string) error {
	var st serverRemoveState
	afterDoubleDash := false

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applyServerRemoveFlag(rest, &i, arg, &st)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "config")
			}
			continue
		}
		if st.targetName != "" {
			return exitcode.InvalidArg(fmt.Sprintf("config server remove 收到多余位置参数 %q", arg))
		}
		st.targetName = strings.TrimSpace(arg)
	}
	if st.targetName == "" {
		return exitcode.InvalidArg("config server remove 缺少服务器名称 <name>")
	}

	cfgStore, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := cfgStore.RemoveServer(st.targetName, st.expectedVer, st.dryRun)
	if err != nil {
		return err
	}
	safeSaved := redactConfig(saved)
	if a.jsonMode {
		return a.writeJSON(map[string]any{
			"dryRun":  st.dryRun,
			"name":    st.targetName,
			"dataDir": resolved,
			"config":  safeSaved,
		})
	}
	if st.dryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 删除服务器 %q 校验通过（目标版本=%d，未写入磁盘）\n", st.targetName, safeSaved.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已删除服务器配置 %q（版本=%d，目录=%s）\n", st.targetName, safeSaved.Version, resolved.Path)
	return nil
}
