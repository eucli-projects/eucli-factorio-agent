package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"eucli-factorio-agent-devtools/common/toolutil"
)

const modRelDir = "mod/eucli-factorio-agent"

type modInfoManifest struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	FactorioVersion string   `json:"factorio_version"`
	Dependencies    []string `json:"dependencies"`
}

type versionManifest struct {
	Version string `json:"version"`
}

var forbiddenAssetExts = map[string]bool{
	".png":   true,
	".jpg":   true,
	".jpeg":  true,
	".ogg":   true,
	".wav":   true,
	".basis": true,
}

type cheatPattern struct {
	token   string
	ruleID  string
	message string
}

var forbiddenCheatTokens = []cheatPattern{
	{token: ".teleport(", ruleID: "MOD-CHEAT-01", message: "禁止调用 .teleport() 瞬移实体或角色"},
	{token: ".cheat_mode", ruleID: "MOD-CHEAT-02", message: "禁止读写 .cheat_mode"},
	{token: "free_materials", ruleID: "MOD-CHEAT-03", message: "禁止提供 free_materials 零成本造物后门"},
	{token: "instant_build", ruleID: "MOD-CHEAT-04", message: "禁止提供 instant_build 瞬建后门"},
	{token: "research_now", ruleID: "MOD-CHEAT-05", message: "禁止提供 research_now 瞬研后门"},
	{token: ".mine{", ruleID: "MOD-CHEAT-06", message: "禁止同步 .mine{} 瞬挖清障，须走真实耗时挖掘状态机"},
	{token: "cargo_pod.force", ruleID: "MOD-21-CRASH", message: "Factorio 2.1 严禁修改在飞 cargo_pod.force（会触发引擎 SIGSEGV）"},
}

func auditModStatic(absRoot string) []toolutil.Finding {
	var findings []toolutil.Finding
	modDir := filepath.Join(absRoot, filepath.FromSlash(modRelDir))
	if st, err := os.Stat(modDir); err != nil || !st.IsDir() {
		return []toolutil.Finding{{
			RuleID:  "MOD-01",
			File:    modRelDir,
			Message: "缺少 Factorio 2.1 模组目录 " + modRelDir,
			FixHint: "创建 mod/eucli-factorio-agent 目录及 info.json / control.lua",
		}}
	}

	findings = append(findings, checkModManifest(absRoot, modDir)...)
	findings = append(findings, checkModTree(absRoot, modDir)...)
	return findings
}

func checkModManifest(absRoot, modDir string) []toolutil.Finding {
	var findings []toolutil.Finding
	infoPath := filepath.Join(modDir, "info.json")
	raw, err := os.ReadFile(infoPath)
	if err != nil {
		return []toolutil.Finding{{
			RuleID:  "MOD-02",
			File:    modRelDir + "/info.json",
			Message: "缺少模组清单 info.json: " + err.Error(),
			FixHint: "补充合法的 Factorio 2.1 info.json",
		}}
	}
	var info modInfoManifest
	if err := json.Unmarshal(raw, &info); err != nil {
		return []toolutil.Finding{{
			RuleID:  "MOD-02",
			File:    modRelDir + "/info.json",
			Message: "info.json JSON 解析失败: " + err.Error(),
			FixHint: "修复 info.json 语法错误",
		}}
	}
	if info.Name != "eucli-factorio-agent" {
		findings = append(findings, toolutil.Finding{
			RuleID:  "MOD-02",
			File:    modRelDir + "/info.json",
			Message: "info.json name 必须为 eucli-factorio-agent，收到 " + info.Name,
			FixHint: "保持与唯一身份定义一致",
		})
	}
	if info.FactorioVersion != "2.1" {
		findings = append(findings, toolutil.Finding{
			RuleID:  "MOD-02",
			File:    modRelDir + "/info.json",
			Message: "info.json factorio_version 必须为 2.1，收到 " + info.FactorioVersion,
			FixHint: "目标引擎为 Factorio 2.1 + Space Age",
		})
	}
	if vRaw, verr := os.ReadFile(filepath.Join(absRoot, "version.json")); verr == nil {
		var vm versionManifest
		if json.Unmarshal(vRaw, &vm) == nil && vm.Version != "" && info.Version != vm.Version {
			findings = append(findings, toolutil.Finding{
				RuleID:  "MOD-SSOT",
				File:    modRelDir + "/info.json",
				Message: "info.json version (" + info.Version + ") 与根 version.json (" + vm.Version + ") 不一致",
				FixHint: "保持模组版本号与 version.json 单一事实源一致",
			})
		}
	}
	return findings
}

func checkModTree(absRoot, modDir string) []toolutil.Finding {
	var findings []toolutil.Finding
	walkErr := filepath.WalkDir(modDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(absRoot, path)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		lowerName := strings.ToLower(d.Name())
		ext := strings.ToLower(filepath.Ext(d.Name()))

		if forbiddenAssetExts[ext] || lowerName == "freeplay.lua" {
			findings = append(findings, toolutil.Finding{
				RuleID:  "MOD-ASSET-01",
				File:    relSlash,
				Message: "禁止在模组仓库中存放游戏贴图/音频或官方脚本资产: " + d.Name(),
				FixHint: "移除版权资产文件，保持纯脚本零资产交付",
			})
			return nil
		}
		if ext != ".lua" {
			return nil
		}
		findings = append(findings, inspectModLuaFile(path, relSlash)...)
		return nil
	})
	if walkErr != nil {
		findings = append(findings, toolutil.Finding{
			RuleID:  "MOD-WALK-ERR",
			File:    modRelDir,
			Message: "遍历模组目录失败: " + walkErr.Error(),
		})
	}
	return findings
}

func inspectModLuaFile(path, relSlash string) []toolutil.Finding {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []toolutil.Finding{{
			RuleID:  "MOD-LUA-READ",
			File:    relSlash,
			Message: "读取 Lua 文件失败: " + err.Error(),
		}}
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	stripped := stripLuaCommentsAndStrings(src)
	var findings []toolutil.Finding
	findings = append(findings, scanLua52Operators(relSlash, stripped)...)
	if !strings.Contains(relSlash, "/scenarios/") {
		findings = append(findings, scanCheatPatterns(relSlash, stripped)...)
	}
	return findings
}

// stripLuaCommentsAndStrings replaces comments and string literals with spaces while preserving line numbers.
func stripLuaCommentsAndStrings(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	n := len(src)
	i := 0
	for i < n {
		if i+1 < n && src[i] == '-' && src[i+1] == '-' {
			i = consumeLuaComment(src, i, &out)
			continue
		}
		if src[i] == '"' || src[i] == '\'' {
			i = consumeLuaShortString(src, i, &out)
			continue
		}
		if eqLen, ok := matchLongBracketOpen(src, i); ok {
			i = consumeLuaLongBracket(src, i, eqLen, &out)
			continue
		}
		out.WriteByte(src[i])
		i++
	}
	return out.String()
}

func consumeLuaComment(src string, start int, out *strings.Builder) int {
	n := len(src)
	if eqLen, ok := matchLongBracketOpen(src, start+2); ok {
		out.WriteString("  ")
		return consumeLuaLongBracket(src, start+2, eqLen, out)
	}
	i := start
	for i < n && src[i] != '\n' {
		out.WriteByte(' ')
		i++
	}
	return i
}

func consumeLuaShortString(src string, start int, out *strings.Builder) int {
	quote := src[start]
	out.WriteByte(' ')
	i := start + 1
	n := len(src)
	for i < n {
		c := src[i]
		if c == '\\' && i+1 < n {
			out.WriteString("  ")
			i += 2
			continue
		}
		if c == '\n' {
			out.WriteByte('\n')
			i++
			break
		}
		out.WriteByte(' ')
		i++
		if c == quote {
			break
		}
	}
	return i
}

func matchLongBracketOpen(src string, pos int) (int, bool) {
	n := len(src)
	if pos >= n || src[pos] != '[' {
		return 0, false
	}
	j := pos + 1
	for j < n && src[j] == '=' {
		j++
	}
	if j < n && src[j] == '[' {
		return j - pos - 1, true
	}
	return 0, false
}

func consumeLuaLongBracket(src string, start, eqLen int, out *strings.Builder) int {
	closing := "]" + strings.Repeat("=", eqLen) + "]"
	n := len(src)
	openLen := eqLen + 2
	for k := 0; k < openLen && start+k < n; k++ {
		out.WriteByte(' ')
	}
	i := start + openLen
	for i < n {
		if strings.HasPrefix(src[i:], closing) {
			for k := 0; k < len(closing); k++ {
				out.WriteByte(' ')
			}
			return i + len(closing)
		}
		if src[i] == '\n' {
			out.WriteByte('\n')
		} else {
			out.WriteByte(' ')
		}
		i++
	}
	return n
}

func scanLua52Operators(relFile, stripped string) []toolutil.Finding {
	var findings []toolutil.Finding
	lines := strings.Split(stripped, "\n")
	for idx, line := range lines {
		lineNo := idx + 1
		if strings.Contains(line, "//") {
			findings = append(findings, toolutil.Finding{
				RuleID:  "LUA52-01",
				File:    relFile,
				Line:    lineNo,
				Message: "检测到 Lua 5.3+ 整除运算符 `//`，Factorio 内置 Lua 5.2 加载时会直接报错",
				FixHint: "请改用 math.floor(a / b)",
			})
		}
		if strings.Contains(line, "<<") || strings.Contains(line, ">>") || strings.Contains(line, "&") || strings.Contains(line, "|") {
			findings = append(findings, toolutil.Finding{
				RuleID:  "LUA52-02",
				File:    relFile,
				Line:    lineNo,
				Message: "检测到 Lua 5.3+ 位运算符（<< / >> / & / |），Factorio 内置 Lua 5.2 不支持",
				FixHint: "请改用 bit32 标准库",
			})
		}
		if hasStandaloneTilde(line) {
			findings = append(findings, toolutil.Finding{
				RuleID:  "LUA52-03",
				File:    relFile,
				Line:    lineNo,
				Message: "检测到 Lua 5.3+ 位运算 `~`（非 `~=`），Factorio 内置 Lua 5.2 不支持",
				FixHint: "若需按位异或或取反请使用 bit32.bxor / bit32.bnot",
			})
		}
	}
	return findings
}

func hasStandaloneTilde(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] != '~' {
			continue
		}
		if i+1 < len(line) && line[i+1] == '=' {
			i++
			continue
		}
		return true
	}
	return false
}

func scanCheatPatterns(relFile, stripped string) []toolutil.Finding {
	var findings []toolutil.Finding
	lines := strings.Split(stripped, "\n")
	for idx, line := range lines {
		for _, pat := range forbiddenCheatTokens {
			if strings.Contains(line, pat.token) {
				findings = append(findings, toolutil.Finding{
					RuleID:  pat.ruleID,
					File:    relFile,
					Line:    idx + 1,
					Message: pat.message,
					FixHint: "移除作弊/高危调用，严格遵守零作弊与 Factorio 2.1 安全红线",
				})
			}
		}
	}
	return findings
}
