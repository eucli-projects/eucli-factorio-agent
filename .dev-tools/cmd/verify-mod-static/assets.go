package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"eucli-factorio-agent-devtools/common/toolutil"
)

const (
	allowedThumbnailRelPath = modRelDir + "/thumbnail.png"
	thumbnailSpecDim        = 144
	thumbnailMaxBytes       = 128 * 1024
)

var forbiddenAssetExts = map[string]bool{
	".png":   true,
	".jpg":   true,
	".jpeg":  true,
	".ogg":   true,
	".wav":   true,
	".basis": true,
}

func checkModAssetFile(absPath, relSlash, baseName string) (toolutil.Finding, bool) {
	lowerName := strings.ToLower(baseName)
	ext := strings.ToLower(filepath.Ext(baseName))
	if !forbiddenAssetExts[ext] && lowerName != "freeplay.lua" {
		return toolutil.Finding{}, false
	}
	if relSlash == allowedThumbnailRelPath {
		return validateModThumbnail(absPath, relSlash)
	}
	return toolutil.Finding{
		RuleID:  "MOD-ASSET-01",
		File:    relSlash,
		Message: "禁止在模组仓库中存放游戏贴图/音频或官方脚本资产: " + baseName,
		FixHint: "移除版权资产文件；仅允许保留符合 144x144 且 <=128KiB 规格的原创 mod/eucli-factorio-agent/thumbnail.png",
	}, true
}

func validateModThumbnail(absPath, relSlash string) (toolutil.Finding, bool) {
	info, err := os.Stat(absPath)
	if err != nil {
		return toolutil.Finding{
			RuleID:  "MOD-ASSET-01",
			File:    relSlash,
			Message: "读取模组缩略图元数据失败: " + err.Error(),
			FixHint: "检查 thumbnail.png 文件可读性",
		}, true
	}
	if info.Size() <= 0 || info.Size() > thumbnailMaxBytes {
		return toolutil.Finding{
			RuleID:  "MOD-ASSET-01",
			File:    relSlash,
			Message: fmt.Sprintf("thumbnail.png 体积超限（%d bytes，允许范围 1..%d bytes）", info.Size(), thumbnailMaxBytes),
			FixHint: "将原创 144x144 PNG 缩略图压缩至 128 KiB 以内",
		}, true
	}
	f, err := os.Open(absPath)
	if err != nil {
		return toolutil.Finding{
			RuleID:  "MOD-ASSET-01",
			File:    relSlash,
			Message: "打开 thumbnail.png 失败: " + err.Error(),
			FixHint: "检查 thumbnail.png 文件权限",
		}, true
	}
	defer func() { _ = f.Close() }()

	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return toolutil.Finding{
			RuleID:  "MOD-ASSET-01",
			File:    relSlash,
			Message: "thumbnail.png 不是合法的 PNG 文件: " + err.Error(),
			FixHint: "提供合法的 144x144 原创 PNG 缩略图",
		}, true
	}
	if cfg.Width != thumbnailSpecDim || cfg.Height != thumbnailSpecDim {
		return toolutil.Finding{
			RuleID:  "MOD-ASSET-01",
			File:    relSlash,
			Message: fmt.Sprintf("thumbnail.png 分辨率不符合 Factorio 官方规格（%dx%d，要求 %dx%d）", cfg.Width, cfg.Height, thumbnailSpecDim, thumbnailSpecDim),
			FixHint: "调整原创 thumbnail.png 为标准 144x144 PNG",
		}, true
	}
	return toolutil.Finding{}, false
}
