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
  actor      角色租约与物理执行（list / claim / release / status / move / mine / craft / place / transfer / configure / construct / repair / space-travel / say）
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
		_, _ = fmt.Fprintf(w, `%s config - 管理便携配置与 Factorio 服务器目标

用法:
  %s config [show]
  %s config set [--log-level debug|info|warn|error] [--note <TEXT> | --note-file <PATH|->] [--expected-version <N>] [--dry-run]
  %s config reset [--expected-version <N>] [--dry-run]
  %s config server [list]
  %s config server add <name> --host <H> --port <P> (--password <PW> | --password-file <PATH|->) [--allow-remote] [--default-actor <ID>] [--script-output-dir <DIR>] [--connect-timeout-ms <N>] [--rpc-timeout-ms <N>] [--idle-timeout-ms <N>] [--expected-version <N>] [--dry-run]
  %s config server remove <name> [--expected-version <N>] [--dry-run]
`, b, b, b, b, b, b, b)
		return nil
	case "ping":
		_, _ = fmt.Fprintf(w, "%s ping [--server <NAME>] - 探测 Factorio RCON 服务器与模组存活状态\n", b)
		return nil
	case "emergency":
		_, _ = fmt.Fprintf(w, `%s emergency - 全局急停开关

用法:
  %s emergency stop [--reason <TEXT>]
  %s emergency reset [--reason <TEXT>]
`, b, b, b)
		return nil
	case "actor":
		_, _ = fmt.Fprintf(w, `%s actor - 多角色租约管理与零作弊物理执行

用法:
  %s actor list
  %s actor claim <actor_id> [--force F] [--surface S] [--x X --y Y] [--heartbeat-timeout-ticks N]
  %s actor release [--actor <ID>] [--epoch <N>] [--destroy]
  %s actor status [--actor <ID>]
  %s actor move --x <X> --y <Y> [--radius R] [--wait-ms N] [--rid ID]
  %s actor mine [--x X --y Y] [--name N] [--type T] [--unit-number U] [--count C] [--radius R]
  %s actor craft --recipe <R> [--count C]
  %s actor place --name <N> --x <X> --y <Y> [--direction D] [--mode single|line] [--count C] [--fast-replace] [--quality Q]
  %s actor transfer --op insert|extract --unit-number <U> --item <I> --count <C> [--args-file <PATH|->]
  %s actor configure (--args-file <PATH|-> | --args-json <JSON>)
  %s actor construct [--x X --y Y] [--radius R]
  %s actor repair (--unit-number <U> | --x <X> --y <Y>)
  %s actor space-travel --op status|board_rocket|land_on_planet [--args-file <PATH|->]
  %s actor say [<message> | --message <TEXT> | --message-file <PATH|->] [--scope force|global|player] [--player <NAME>] [--bubble=true|false] [--bubble-ticks N]
`, b, b, b, b, b, b, b, b, b, b, b, b, b, b, b)
		return nil
	case "world":
		_, _ = fmt.Fprintf(w, `%s world - 正交世界感知、双模视觉快照与标注

用法:
  %s world overview [--surface S] [--cell-size N]
  %s world observe [--x X --y Y] [--radius R] [--max-bytes N] [--cursor C] [--fields f1,f2] [--types t1,t2] [--names n1,n2]
  %s world inspect (--unit-number <U> | --x <X> --y <Y> [--name N])
  %s world annotate (--args-file <PATH|-> | --args-json <JSON>)
  %s world snapshot [--mode auto|schematic|native] [--surface S] [--x X --y Y] [--width W] [--height H] [--radius R] [--tile-px N] [--grid=true|false] [--coords=true|false] [--legend=true|false] [--zoom Z] [--res-w W] [--res-h H] [--script-output-dir DIR] [--out PATH.png] [--include-base64]
`, b, b, b, b, b, b)
		return nil
	case "events":
		_, _ = fmt.Fprintf(w, `%s events - 游戏事件环查询

用法:
  %s events summary
  %s events poll [--cursor N] [--limit N]
`, b, b, b)
		return nil
	case "task":
		_, _ = fmt.Fprintf(w, `%s task - 任务生命周期与只读 WAL 对账

用法:
  %s task wait --task-id <ID> [--wait-ms N]
  %s task status [--task-id <ID> | --rid <RID> | --actor <ID>]
  %s task cancel [--actor <ID>] [--epoch <N>] [--reason R] [--cancel-crafting]
  %s task resume --rid <RID>
  %s task uncertain [--actor <ID>]
  %s task queue (--args-file <PATH|-> | --args-json <JSON>)
`, b, b, b, b, b, b, b)
		return nil
	case "bp":
		_, _ = fmt.Fprintf(w, `%s bp - 离线蓝图解析与在线虚影规划

用法:
  %s bp inspect (--string <BP> | --string-file <PATH|->) [--raw] [--data-file <JSON>]
  %s bp plan --op <place_ghosts|remove_ghosts|mark_deconstruction|get_occupancy|trace_belt|check_train_stop|find_buildable> (--args-file <PATH|-> | --args-json <JSON>) [--dry-run]
`, b, b, b)
		return nil
	case "calc":
		_, _ = fmt.Fprintf(w, `%s calc - 离线 Factorio 2.1 配比与产线求解（需 --data-file 或 --factorio-bin）

用法:
  %s calc ratio --recipe <R> --rate <N> [--machine M] [--quality Q] [--modules m1,m2] [--beacon-count N] [--beacon-modules b1,b2] (--data-file <JSON> | --factorio-bin <PATH>)
  %s calc chain --target <T> --rate <N> [--planet P] [--allow-recycling] [--max-depth N] (--data-file <JSON> | --factorio-bin <PATH>)
`, b, b, b)
		return nil
	case "proto":
		_, _ = fmt.Fprintf(w, `%s proto - 离线 Factorio 2.1 原型与配方查询（需 --data-file 或 --factorio-bin）

用法:
  %s proto lookup --type <T> --name <N> [--fields f1,f2] (--data-file <JSON> | --factorio-bin <PATH>)
  %s proto recipe --name <N> (--data-file <JSON> | --factorio-bin <PATH>)
`, b, b, b)
		return nil
	case "guide":
		_, _ = fmt.Fprintf(w, `%s guide - 阅读离线内嵌多主题指南

用法:
  %s guide            列出全部内嵌指南主题目录
  %s guide <主题名>   阅读指定主题全文
  %s guide all        顺序输出全部指南主题
`, b, b, b, b)
		return nil
	case "version":
		_, _ = fmt.Fprintf(w, "%s version - 输出来自 version.json 的唯一语义化版本号\n", b)
		return nil
	case "help":
		_, _ = fmt.Fprintf(w, "%s help [config|ping|emergency|actor|world|events|task|bp|calc|proto|guide|version|help] - 查看根帮助或指定子命令帮助\n", b)
		return nil
	default:
		return exitcode.InvalidArg(fmt.Sprintf("未知帮助主题 %q（可用: config | ping | emergency | actor | world | events | task | bp | calc | proto | guide | version | help）", sub))
	}
}
