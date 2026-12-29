package cli

import (
	"fmt"
	"io"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
)

func printRootHelp(w io.Writer) {
	_, _ = fmt.Fprintf(w, `%s %s - %s

用法:
  %s [全局选项] <子命令> [参数...]

子命令:
  config     管理便携配置与 Factorio RCON 服务器列表（show / set / reset / server）
  ping       探活当前目标 Factorio RCON 服务器与模组状态
  emergency  触发或解除全局急停（stop / reset）
  actor      角色租约与物理执行（list / claim / release / status / profile / move / mine / craft / place / transfer / configure / construct / repair / vehicle / space-travel / say）
  world      正交世界感知、双模视觉快照与标注（overview / observe / inspect / annotate / snapshot）
  events     查看与拉取游戏事件环（summary / poll）
  task       长任务等待、查询、取消、离线对账与队列提交（wait / status / cancel / resume / uncertain / queue）
  bp         离线蓝图解码与零破坏虚影规划（inspect / plan）
  calc       离线 Factorio 2.1 精确配比与行星产线求解（ratio / chain）
  proto      离线 Factorio 2.1 原型与配方摘要查询（lookup / recipe）
  guide      阅读离线内嵌多主题指南（无参数列目录 / <主题名> / all）
  version    输出语义化版本号
  help       查看根帮助或子命令帮助

全局选项:
  --data-dir <DIR>   显式覆盖便携数据目录（优先级高于 %s 与默认便携目录）
  --server <NAME>    指定目标服务器名（环境变量 %s；多目标模式必填）
  --actor <ID>       指定工程师角色 ID（环境变量 %s）
  --epoch <N>        指定角色租约纪元围栏
  --wait-ms <N>      写操作或等待命令的有界等待窗口（毫秒）
  --rid <ID>         显式指定幂等请求标识 request_id
  --json             以稳定 JSON 信封输出结果
  -v, --version      输出版本号
  -h, --help         显示帮助信息

退出码:
  0  成功
  1  内部/通用错误
  2  参数或校验错误
  3  配置或数据目录非法
  4  外部连接、I/O 或游戏规则拒绝
  5  目标资源不存在
  6  并发版本、租约或幂等/UNCERTAIN 冲突
`, identity.BinName, euclifactorioagent.Version(), identity.Summary, identity.BinName,
		identity.DataDirEnvVar, identity.ServerEnvVar, identity.ActorEnvVar)
}

func printSubcommandHelp(w io.Writer, sub string) error {
	b := identity.BinName
	switch sub {
	case "config":
		printConfigHelp(w, b)
	case "ping":
		_, _ = fmt.Fprintf(w, "%s ping [--server <NAME>] - 探测 Factorio RCON 服务器与模组存活状态\n", b)
	case "emergency":
		_, _ = fmt.Fprintf(w, "%s emergency - 全局急停开关\n\n用法:\n  %s emergency stop [--reason <TEXT>]\n  %s emergency reset [--reason <TEXT>]\n", b, b, b)
	case "actor":
		printActorHelp(w, b)
	case "world":
		printWorldHelp(w, b)
	case "events":
		printEventsHelp(w, b)
	case "task":
		printTaskHelp(w, b)
	case "bp":
		printBPHelp(w, b)
	case "calc":
		printCalcHelp(w, b)
	case "proto":
		printProtoHelp(w, b)
	case "guide":
		_, _ = fmt.Fprintf(w, "%s guide - 阅读离线内嵌多主题指南\n\n用法:\n  %s guide            列出全部内嵌指南主题目录\n  %s guide <主题名>   阅读指定主题全文\n  %s guide all        顺序输出全部指南主题\n", b, b, b, b)
	case "version":
		_, _ = fmt.Fprintf(w, "%s version - 输出来自 version.json 的唯一语义化版本号\n", b)
	case "help":
		_, _ = fmt.Fprintf(w, "%s help [config|ping|emergency|actor|world|events|task|bp|calc|proto|guide|version|help] - 查看根帮助或指定子命令帮助\n", b)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("未知帮助主题 %q（可用: config | ping | emergency | actor | world | events | task | bp | calc | proto | guide | version | help）", sub))
	}
	return nil
}
