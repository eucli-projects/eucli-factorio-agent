package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"eucli-factorio-agent-devtools/common/toolutil"
)

type report struct {
	Name     string             `json:"name"`
	Passed   bool               `json:"passed"`
	Findings []toolutil.Finding `json:"findings,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("verify-mod-static", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "目标仓库根目录")
	asJSON := fs.Bool("json", false, "以 JSON 格式输出结果")
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintln(stdout, "用法: verify-mod-static [--root <DIR>] [--json] [--help]")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "[verify-mod-static] 不支持位置参数: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	absRoot, err := toolutil.ResolveExistingDir(*root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-mod-static] %v\n", err)
		return 2
	}

	findings := auditModStatic(absRoot)
	if *asJSON {
		rep := report{Name: "verify-mod-static", Passed: len(findings) == 0, Findings: findings}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		_ = enc.Encode(rep)
		if len(findings) > 0 {
			return 1
		}
		return 0
	}

	if len(findings) > 0 {
		for _, f := range findings {
			_, _ = fmt.Fprintln(stderr, f.String())
		}
		_, _ = fmt.Fprintf(stderr, "[verify-mod-static] FAIL (%d findings)\n", len(findings))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "[verify-mod-static] PASS: Lua 5.2 语法、零作弊禁令、2.1 清单与无版权资产全部通过")
	return 0
}
