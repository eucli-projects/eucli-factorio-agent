package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/service"
	"eucli-factorio-agent/internal/store"
)

type appContext struct {
	stdin           io.Reader
	stdout          io.Writer
	stderr          io.Writer
	jsonMode        bool
	dataDirProvided bool
	dataDirValue    string
	serverProvided  bool
	serverValue     string
	actorProvided   bool
	actorValue      string
	epoch           int64
	epochSet        bool
	waitMs          int
	waitMsSet       bool
	rid             string
}

// Run executes the CLI with explicit I/O streams and returns a semantic exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	app := &appContext{
		stdin:  stdin,
		stdout: stdout,
		stderr: stderr,
	}
	err := app.execute(args)
	if err == nil {
		return exitcode.OK
	}
	appErr := exitcode.FromError(err)
	if app.jsonMode {
		_ = app.writeJSONRaw(map[string]any{
			"ok":    false,
			"error": appErr,
		})
	} else {
		_, _ = fmt.Fprintf(app.stderr, "错误 %s\n", appErr.Error())
	}
	return appErr.ExitCode
}

func (a *appContext) execute(args []string) error {
	rest, showHelp, showVersion, err := a.parseRootFlags(args)
	if err != nil {
		return err
	}
	if showVersion {
		if len(rest) > 0 {
			return exitcode.InvalidArg(fmt.Sprintf("-v/--version 不能与子命令 %q 同时使用", rest[0]))
		}
		return a.cmdVersion(nil)
	}
	if showHelp || len(rest) == 0 {
		if len(rest) > 0 {
			return printSubcommandHelp(a.stdout, strings.ToLower(rest[0]))
		}
		printRootHelp(a.stdout)
		return nil
	}

	sub := strings.ToLower(rest[0])
	subArgs := rest[1:]
	switch sub {
	case "help":
		return a.cmdHelp(subArgs)
	case "version":
		return a.cmdVersion(subArgs)
	case "guide":
		return a.cmdGuide(subArgs)
	case "config":
		return a.cmdConfig(subArgs)
	case "ping":
		return a.cmdPing(subArgs)
	case "emergency":
		return a.cmdEmergency(subArgs)
	case "actor":
		return a.cmdActor(subArgs)
	case "world":
		return a.cmdWorld(subArgs)
	case "events":
		return a.cmdEvents(subArgs)
	case "task":
		return a.cmdTask(subArgs)
	case "bp":
		return a.cmdBP(subArgs)
	case "calc":
		return a.cmdCalc(subArgs)
	case "proto":
		return a.cmdProto(subArgs)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("未知子命令 %q（使用 --help 查看可用子命令）", rest[0]))
	}
}

// parseRootFlags consumes global flags strictly BEFORE the first subcommand token (or `--`).
// Subcommand flags (and common flags placed after the subcommand) are parsed by each subcommand
// so value-taking subcommand options like `--note -h` or `--note --json` are never stolen.
func (a *appContext) parseRootFlags(args []string) ([]string, bool, bool, error) {
	showHelp := false
	showVersion := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return args[i+1:], showHelp, showVersion, nil
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return args[i:], showHelp, showVersion, nil
		}
		name, inline, hasInline := splitFlag(arg)
		switch name {
		case "-v", "--version":
			if hasInline {
				return nil, false, false, exitcode.InvalidArg(fmt.Sprintf("参数 %s 不接受赋值", name))
			}
			showVersion = true
		default:
			handled, wantHelp, err := a.consumeServiceFlag(args, &i, name, inline, hasInline)
			if err != nil {
				return nil, false, false, err
			}
			if wantHelp {
				showHelp = true
				continue
			}
			if !handled {
				return nil, false, false, exitcode.InvalidArg(fmt.Sprintf("未知全局参数 %q（使用 --help 查看用法）", arg))
			}
		}
	}
	return nil, showHelp, showVersion, nil
}

// consumeCommonFlag handles `--json`, `--data-dir`, and `-h`/`--help` inside any flag loop.
func (a *appContext) consumeCommonFlag(args []string, idx *int, name, inline string, hasInline bool) (bool, bool, error) {
	switch name {
	case "-h", "--help":
		if hasInline {
			return false, false, exitcode.InvalidArg(fmt.Sprintf("参数 %s 不接受赋值", name))
		}
		return true, true, nil
	case "--json":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		a.jsonMode = val
		return true, false, nil
	case "--data-dir":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		a.dataDirProvided = true
		a.dataDirValue = raw
		return true, false, nil
	default:
		return false, false, nil
	}
}

// consumeServiceFlag handles common flags plus connection/execution context flags:
// `--server`, `--actor`, `--epoch`, `--wait-ms`, and `--rid`.
func (a *appContext) consumeServiceFlag(args []string, idx *int, name, inline string, hasInline bool) (bool, bool, error) {
	if handled, wantHelp, err := a.consumeCommonFlag(args, idx, name, inline, hasInline); handled || err != nil {
		return handled, wantHelp, err
	}
	switch name {
	case "--server":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		if strings.TrimSpace(raw) == "" {
			return false, false, exitcode.InvalidArg("--server 不能为空")
		}
		a.serverProvided = true
		a.serverValue = strings.TrimSpace(raw)
		return true, false, nil
	case "--actor":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		if strings.TrimSpace(raw) == "" {
			return false, false, exitcode.InvalidArg("--actor 不能为空")
		}
		a.actorProvided = true
		a.actorValue = strings.TrimSpace(raw)
		return true, false, nil
	case "--epoch":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		v, err := parseNonNegInt64(raw, name)
		if err != nil {
			return false, false, err
		}
		a.epoch = v
		a.epochSet = true
		return true, false, nil
	case "--wait-ms":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, false, err
		}
		a.waitMs = v
		a.waitMsSet = true
		return true, false, nil
	case "--rid":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, false, err
		}
		if strings.TrimSpace(raw) == "" {
			return false, false, exitcode.InvalidArg("--rid 不能为空")
		}
		a.rid = strings.TrimSpace(raw)
		return true, false, nil
	default:
		return false, false, nil
	}
}

func (a *appContext) resolveServerName() string {
	if a.serverProvided {
		return a.serverValue
	}
	return strings.TrimSpace(os.Getenv(identity.ServerEnvVar))
}

func (a *appContext) resolveActorID() string {
	if a.actorProvided {
		return a.actorValue
	}
	return strings.TrimSpace(os.Getenv(identity.ActorEnvVar))
}

func (a *appContext) cmdHelp(args []string) error {
	var pos []string
	afterDoubleDash := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeCommonFlag(args, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "help")
			}
			if !handled {
				return exitcode.InvalidArg(fmt.Sprintf("help 不支持参数 %q", arg))
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) > 1 {
		return exitcode.InvalidArg(fmt.Sprintf("help 最多接受 1 个主题参数，收到多余参数 %q", pos[1]))
	}
	if len(pos) == 0 {
		printRootHelp(a.stdout)
		return nil
	}
	return printSubcommandHelp(a.stdout, strings.ToLower(pos[0]))
}

func (a *appContext) cmdVersion(args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeCommonFlag(args, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "version")
			}
			if handled {
				continue
			}
		}
		return exitcode.InvalidArg(fmt.Sprintf("version 不支持多余参数 %q", arg))
	}
	ver := euclifactorioagent.Version()
	if a.jsonMode {
		return a.writeJSON(map[string]any{"version": ver})
	}
	_, _ = fmt.Fprintln(a.stdout, ver)
	return nil
}

func (a *appContext) openStore() (*store.Store, datadir.Resolved, error) {
	resolved, err := datadir.Resolve(a.dataDirProvided, a.dataDirValue)
	if err != nil {
		return nil, datadir.Resolved{}, err
	}
	return store.New(resolved), resolved, nil
}

func (a *appContext) openService() (*service.Client, error) {
	resolved, err := datadir.Resolve(a.dataDirProvided, a.dataDirValue)
	if err != nil {
		return nil, err
	}
	return service.Open(service.Options{
		DataDir:    resolved,
		ServerName: a.resolveServerName(),
		ActorID:    a.resolveActorID(),
		Epoch:      a.epoch,
	})
}

func (a *appContext) openOfflineService() (*service.Client, error) {
	resolved, err := datadir.Resolve(a.dataDirProvided, a.dataDirValue)
	if err != nil {
		return nil, err
	}
	return service.OpenOffline(resolved, nil)
}

func (a *appContext) writeJSON(data any) error {
	return a.writeJSONRaw(map[string]any{
		"ok":   true,
		"data": data,
	})
}

func (a *appContext) writeJSONRaw(payload any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		return exitcode.InternalErr("编码 JSON 输出失败", err)
	}
	_, err := a.stdout.Write(buf.Bytes())
	return err
}
