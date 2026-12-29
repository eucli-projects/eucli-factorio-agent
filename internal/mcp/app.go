package mcp

import (
	"fmt"
	"io"
	"strings"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
)

// Run executes the standalone MCP server binary (physically separated from efactorio CLI).
// Full stdio and Streamable HTTP JSON-RPC 2.0 tool execution is wired in Stage 2.
func Run(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	for _, arg := range args {
		switch strings.TrimSpace(arg) {
		case "-v", "--version":
			_, _ = fmt.Fprintln(stdout, euclifactorioagent.Version())
			return exitcode.OK
		case "-h", "--help":
			printHelp(stdout)
			return exitcode.OK
		}
	}
	_, _ = fmt.Fprintf(stderr, "错误 [NOT_CONFIGURED] %s 需要通过 --transport stdio|http 启动并绑定 Factorio 服务器配置（使用 --help 查看用法）\n", identity.MCPBinName)
	return exitcode.InvalidArgument
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprintf(w, `%s %s - %s

用法:
  %s --transport stdio [--server <NAME>] [--actor <ACTOR_ID>] [--data-dir <DIR>]
  %s --transport http --listen 127.0.0.1:PORT [--server <NAME>] [--actor <ACTOR_ID>] [--data-dir <DIR>]

选项:
  --transport <stdio|http>  MCP 传输方式（默认 stdio）
  --listen <ADDR>           Streamable HTTP 监听地址（仅 http 模式）
  --server <NAME>           目标 Factorio 服务器配置名（多目标模式必填）
  --actor <ACTOR_ID>        会话默认绑定的游戏内工程师角色标识
  --data-dir <DIR>          便携数据目录（优先于 %s）
  -v, --version             输出版本号
  -h, --help                显示帮助信息
`, identity.MCPBinName, euclifactorioagent.Version(), identity.MCPSummary, identity.MCPBinName, identity.MCPBinName, identity.DataDirEnvVar)
}
