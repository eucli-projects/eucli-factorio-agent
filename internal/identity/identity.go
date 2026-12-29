package identity

// Single source of truth for CLI, MCP server, mod, and portable storage identifiers.
const (
	BinName          = "efactorio"
	MCPBinName       = "efactorio-mcp"
	ModName          = "eucli-factorio-agent"
	RemoteInterface  = "eucli_factorio_agent"
	ModCommand       = "efa"
	ResponsePrefix   = "EUCLI_RPC:"
	Summary          = "Factorio 2.1 + Space Age 被动多角色零作弊模组配套独立命令行工具"
	MCPSummary       = "Factorio 2.1 + Space Age 被动多角色零作弊模组配套独立 MCP 工具服务端"
	DataDirSubfolder = "efactorio-data"
	DataDirEnvVar    = "EFACTORIO_DATA_DIR"
	ActorEnvVar      = "EFACTORIO_ACTOR"
	ServerEnvVar     = "EFACTORIO_SERVER"
	LockFileName     = ".efactorio.lock"
	ConfigFileName   = "config.json"
	LedgerFileName   = "ledger.jsonl"
)
