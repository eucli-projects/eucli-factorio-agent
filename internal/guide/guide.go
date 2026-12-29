package guide

import (
	"fmt"
	"strings"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/exitcode"
)

// Topic describes one embedded offline guide chapter (single source of truth in docs/*.md).
type Topic struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	When    string `json:"when"`
	Path    string `json:"-"`
}

var catalog = []Topic{
	{
		Name:    "overview",
		Title:   "体系概览与双二进制架构",
		Summary: "游戏内纯被动多角色模组、独立 CLI 与独立 MCP 的职责边界与物理拆离",
		When:    "首次接触本仓或梳理模块边界时",
		Path:    "docs/overview.md",
	},
	{
		Name:    "usage",
		Title:   "配置、连接与安全写操作",
		Summary: "便携数据目录优先级、单/多服务器规则、双模输出、退出码、写操作保护与常用动作 JSON 载荷速查",
		When:    "配置连接目标、接入自动化脚本或查阅常用动作参数时",
		Path:    "docs/usage.md",
	},
	{
		Name:    "protocol",
		Title:   "游戏侧协议契约与零作弊规范",
		Summary: "/efa 自定义命令帧格式、请求/回执信封、租约围栏、全量能力簇（20 MCP 工具、双模视觉快照、双向聊天与载具）与绝对零作弊红线",
		When:    "开发模组能力、桥接协议或外部工具集成时",
		Path:    "docs/protocol.md",
	},
}

// List returns all registered embedded guide topics.
func List() []Topic {
	out := make([]Topic, len(catalog))
	copy(out, catalog)
	return out
}

// Read returns one embedded topic's metadata and cleaned Markdown body.
func Read(name string) (Topic, string, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, t := range catalog {
		if t.Name == key {
			raw, err := euclifactorioagent.DocsFS.ReadFile(t.Path)
			if err != nil {
				return Topic{}, "", exitcode.InternalErr(fmt.Sprintf("读取内嵌指南 %q 失败", key), err)
			}
			return t, cleanDocForCLI(string(raw)), nil
		}
	}
	names := make([]string, 0, len(catalog))
	for _, t := range catalog {
		names = append(names, t.Name)
	}
	return Topic{}, "", exitcode.NotFoundErr(
		"GUIDE_NOT_FOUND",
		fmt.Sprintf("指南主题 %q 不存在；可用主题：%s（或 all）", name, strings.Join(names, ", ")),
	)
}

// ReadAll concatenates all embedded guide chapters in catalog order.
func ReadAll() (string, error) {
	var b strings.Builder
	for i, t := range catalog {
		raw, err := euclifactorioagent.DocsFS.ReadFile(t.Path)
		if err != nil {
			return "", exitcode.InternalErr(fmt.Sprintf("读取内嵌指南 %q 失败", t.Name), err)
		}
		if i > 0 {
			b.WriteString("\n\n---\n\n")
		}
		b.WriteString(strings.TrimSpace(cleanDocForCLI(string(raw))))
	}
	b.WriteByte('\n')
	return b.String(), nil
}

func cleanDocForCLI(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[0]), "> 归属：") {
		lines = lines[1:]
		for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
			lines = lines[1:]
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
}
