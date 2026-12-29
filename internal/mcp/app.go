package mcp

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/service"
)

type cliConfig struct {
	showVersion       bool
	showHelp          bool
	transport         string
	listenAddr        string
	allowRemoteListen bool
	serverName        string
	actorID           string
	lockActor         bool
	dataDirProvided   bool
	dataDir           string
	dataFile          string
	factorioBin       string
	modDir            string
	maxInFlight       int
}

// Run executes the standalone MCP server binary (physically separated from efactorio CLI)
// with OS signal handling wired for graceful shutdown.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return RunWithContext(ctx, args, stdin, stdout, stderr)
}

// RunWithContext executes the standalone MCP server under an explicit lifecycle context.
func RunWithContext(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cfg, err := parseCLIFlags(args)
	if err != nil {
		return printCLIError(stderr, err)
	}
	if cfg.showVersion {
		_, _ = fmt.Fprintln(stdout, euclifactorioagent.Version())
		return exitcode.OK
	}
	if cfg.showHelp {
		printHelp(stdout)
		return exitcode.OK
	}
	if err := validateCLIConfig(&cfg); err != nil {
		return printCLIError(stderr, err)
	}

	svc, err := openMCPService(cfg)
	if err != nil {
		return printCLIError(stderr, err)
	}
	defer func() { _ = svc.Close() }()

	srv, err := NewServer(ServerConfig{
		Service:     svc,
		BoundActor:  cfg.actorID,
		LockActor:   cfg.lockActor,
		DataFile:    cfg.dataFile,
		FactorioBin: cfg.factorioBin,
		ModDir:      cfg.modDir,
		MaxInFlight: cfg.maxInFlight,
	})
	if err != nil {
		return printCLIError(stderr, err)
	}
	defer func() { _ = srv.Close() }()

	var runErr error
	switch cfg.transport {
	case "stdio":
		runErr = ServeStdio(ctx, srv, stdin, stdout, stderr)
	case "http":
		runErr = ServeHTTP(ctx, srv, HTTPConfig{
			ListenAddr:        cfg.listenAddr,
			AllowRemoteListen: cfg.allowRemoteListen,
			ReadyWriter:       stdout,
		})
	default:
		runErr = exitcode.InvalidArg(fmt.Sprintf("不支持的传输模式 %q（可选: stdio | http）", cfg.transport))
	}
	if runErr != nil {
		return printCLIError(stderr, runErr)
	}
	return exitcode.OK
}

func printCLIError(stderr io.Writer, err error) int {
	appErr := exitcode.FromError(err)
	_, _ = fmt.Fprintf(stderr, "错误 %s\n", appErr.Error())
	return appErr.ExitCode
}

func parseCLIFlags(args []string) (cliConfig, error) {
	cfg := cliConfig{
		transport:  "stdio",
		listenAddr: DefaultListenAddr,
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return cfg, exitcode.InvalidArg(fmt.Sprintf("不支持多余的位置参数 %q", args[i+1]))
			}
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return cfg, exitcode.InvalidArg(fmt.Sprintf("不支持位置参数 %q（使用 --help 查看用法）", arg))
		}
		name, inline, hasInline := splitMCPFlag(arg)
		if err := applyMCPFlag(&cfg, args, &i, name, inline, hasInline); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

func applyMCPFlag(cfg *cliConfig, args []string, idx *int, name, inline string, hasInline bool) error {
	switch name {
	case "-v", "--version":
		if hasInline {
			return exitcode.InvalidArg(fmt.Sprintf("参数 %s 不接受赋值", name))
		}
		cfg.showVersion = true
		return nil
	case "-h", "--help":
		if hasInline {
			return exitcode.InvalidArg(fmt.Sprintf("参数 %s 不接受赋值", name))
		}
		cfg.showHelp = true
		return nil
	case "--allow-remote-listen":
		v, err := parseMCPBoolFlag(name, inline, hasInline)
		if err != nil {
			return err
		}
		cfg.allowRemoteListen = v
		return nil
	case "--lock-actor":
		v, err := parseMCPBoolFlag(name, inline, hasInline)
		if err != nil {
			return err
		}
		cfg.lockActor = v
		return nil
	default:
		return applyMCPValueFlag(cfg, args, idx, name, inline, hasInline)
	}
}

func applyMCPValueFlag(cfg *cliConfig, args []string, idx *int, name, inline string, hasInline bool) error {
	val, err := consumeMCPFlagValue(args, idx, name, inline, hasInline)
	if err != nil {
		return err
	}
	switch name {
	case "--transport":
		cfg.transport = strings.ToLower(strings.TrimSpace(val))
	case "--listen":
		cfg.listenAddr = strings.TrimSpace(val)
	case "--server":
		cfg.serverName = strings.TrimSpace(val)
	case "--actor":
		cfg.actorID = strings.TrimSpace(val)
	case "--data-dir":
		cfg.dataDirProvided = true
		cfg.dataDir = val
	case "--data-file":
		cfg.dataFile = strings.TrimSpace(val)
	case "--factorio-bin":
		cfg.factorioBin = strings.TrimSpace(val)
	case "--mod-dir":
		cfg.modDir = strings.TrimSpace(val)
	case "--max-in-flight":
		n, perr := strconv.Atoi(strings.TrimSpace(val))
		if perr != nil || n < 1 {
			return exitcode.InvalidArg(fmt.Sprintf("--max-in-flight 必须是 >= 1 的整数，收到 %q", val))
		}
		cfg.maxInFlight = n
	default:
		return exitcode.InvalidArg(fmt.Sprintf("未知参数 %q（使用 --help 查看用法）", name))
	}
	return nil
}

func validateCLIConfig(cfg *cliConfig) error {
	if cfg.transport != "stdio" && cfg.transport != "http" {
		return exitcode.InvalidArg(fmt.Sprintf("不支持的传输模式 %q（仅允许 stdio 或 http）", cfg.transport))
	}
	if cfg.transport == "http" {
		if err := ValidateListenAddr(cfg.listenAddr, cfg.allowRemoteListen); err != nil {
			return err
		}
	}
	if cfg.serverName == "" {
		cfg.serverName = strings.TrimSpace(os.Getenv(identity.ServerEnvVar))
	}
	if cfg.actorID == "" {
		cfg.actorID = strings.TrimSpace(os.Getenv(identity.ActorEnvVar))
	}
	return nil
}

func openMCPService(cfg cliConfig) (*service.Client, error) {
	resolved, err := datadir.Resolve(cfg.dataDirProvided, cfg.dataDir)
	if err != nil {
		return nil, err
	}
	svc, err := service.Open(service.Options{
		DataDir:    resolved,
		ServerName: cfg.serverName,
		ActorID:    cfg.actorID,
	})
	if err == nil {
		return svc, nil
	}
	appErr := exitcode.FromError(err)
	// Allow offline-capable startup (blueprint decode, calc_production, proto_query,
	// tools/list) when zero servers are configured and no explicit --server was requested.
	if appErr.Code == "NO_SERVER_CONFIGURED" && cfg.serverName == "" {
		offline, offErr := service.OpenOffline(resolved, nil)
		if offErr != nil {
			return nil, offErr
		}
		if cfg.actorID != "" {
			offline.SetLease(cfg.actorID, 0)
		}
		return offline, nil
	}
	return nil, err
}

func splitMCPFlag(raw string) (string, string, bool) {
	if strings.HasPrefix(raw, "--") {
		if k, v, ok := strings.Cut(raw, "="); ok {
			return k, v, true
		}
	}
	return raw, "", false
}

func consumeMCPFlagValue(args []string, idx *int, name, inline string, hasInline bool) (string, error) {
	if hasInline {
		return inline, nil
	}
	if *idx+1 >= len(args) {
		return "", exitcode.InvalidArg(fmt.Sprintf("参数 %s 缺少取值", name))
	}
	*idx++
	return args[*idx], nil
}

func parseMCPBoolFlag(name, inline string, hasInline bool) (bool, error) {
	if !hasInline {
		return true, nil
	}
	v, err := strconv.ParseBool(strings.TrimSpace(inline))
	if err != nil {
		return false, exitcode.InvalidArg(fmt.Sprintf("布尔参数 %s 的取值 %q 非法（仅接受 true/false）", name, inline))
	}
	return v, nil
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprintf(w, `%s %s - %s

用法:
  %s --transport stdio [--server <NAME>] [--actor <ACTOR_ID>] [--lock-actor] [--data-dir <DIR>]
  %s --transport http --listen 127.0.0.1:PORT [--allow-remote-listen] [--server <NAME>] [--actor <ACTOR_ID>] [--lock-actor]

选项:
  --transport <stdio|http>  MCP 传输方式（默认 stdio）
  --listen <ADDR>           Streamable HTTP 监听地址（默认 %s，支持 :0 动态端口）
  --allow-remote-listen     显式放行非回环监听地址（默认仅允许 127.0.0.1 / localhost / ::1）
  --server <NAME>           目标 Factorio 服务器配置名（优先于 %s；多目标模式必填）
  --actor <ACTOR_ID>        会话默认绑定的游戏内工程师角色标识（优先于 %s）
  --lock-actor              启用租约围栏：拒绝操控非绑定 actor_id 的写工具（返回 UNAUTHORIZED）
  --data-dir <DIR>          便携数据目录（优先于 %s）
  --data-file <JSON>        Factorio 2.1 离线 data-raw-dump.json 路径（用于离线算力）
  --factorio-bin <PATH>     显式指定离线 Factorio 可执行文件路径（绝不自动扫描宿主机）
  --mod-dir <DIR>           配合 --factorio-bin 使用的只读模组目录
  --max-in-flight <N>       普通并发请求上限（默认 %d；task_cancel/emergency_stop 走独立预留槽）
  -v, --version             输出版本号
  -h, --help                显示帮助信息
`,
		identity.MCPBinName, euclifactorioagent.Version(), identity.MCPSummary,
		identity.MCPBinName, identity.MCPBinName,
		DefaultListenAddr, identity.ServerEnvVar, identity.ActorEnvVar, identity.DataDirEnvVar,
		DefaultMaxInFlight,
	)
}
